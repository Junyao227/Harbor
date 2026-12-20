package flow

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"

	"github.com/chixi/harbor/internal/fingerprint"
	"github.com/chixi/harbor/internal/netx"
)

// Deps 是开户所需的外部依赖，便于测试替换。
type Deps struct {
	Acquire  func(ctx context.Context) (email string, orderID int64, err error)
	WaitCode func(ctx context.Context, orderID int64, timeout time.Duration) string
	Done     func(ctx context.Context, orderID int64)
	Cancel   func(ctx context.Context, orderID int64)
	MarkNext func(ctx context.Context, orderID int64)
	Renew    func(ctx context.Context) (proxy, ip string, err error)
	Log      func(format string, args ...any)
}

// Request 是一次开户的输入。
type Request struct {
	Email       string
	OrderID     int64
	SetPassword bool
	EnableMFA   bool
	SaveSession bool
}

// Result 是开户产物。
type Result struct {
	Email       string
	Password    string
	Secret      string
	Name        string
	Birthdate   string
	Token       string
	SessionJSON string
	FPJSON      string
	Proxy       string
	IP          string
	HasPassword bool
}

var errNoCode = errors.New("等不到验证码")

// Register 跑完整条链路。出口在调用前已由上层固定并传入。
func Register(ctx context.Context, s *Session, d Deps, req Request) (*Result, error) {
	log := d.Log
	stage := "打开验证页"
	log("正在处理 %s —— %s", req.Email, stage)

	var prePassword string
	var pwRegistered bool
	if req.SetPassword {
		if err := s.BootstrapForPasswordSignup(ctx); err != nil {
			return nil, wrap(stage, err)
		}
		humanPause(ctx, 700, 1800)

		stage = "密码注册"
		prePassword = randomPassword()
		log("正在处理 %s —— %s", req.Email, stage)
		if ok, perr := s.RegisterWithPassword(ctx, req.Email, prePassword); ok {
			pwRegistered = true
			log("%s 已走标准密码注册流（authorize/continue -> user/register -> email-otp/send）", req.Email)
		} else {
			log("%s 标准密码注册流未命中（%v），回退免密发码注册", req.Email, perr)
			if berr := s.Bootstrap(ctx, req.Email); berr != nil {
				return nil, wrap("打开验证页", berr)
			}
			humanPause(ctx, 500, 1200)
		}
	} else {
		if err := s.Bootstrap(ctx, req.Email); err != nil {
			return nil, wrap(stage, err)
		}
		humanPause(ctx, 700, 1800)
	}

	if !pwRegistered {
		stage = "发送验证码"
		log("正在处理 %s —— %s", req.Email, stage)
		if err := s.SendOTP(ctx); err != nil {
			return nil, wrap(stage, err)
		}
	}

	var page string
	var lastCode string
	var err error
	for otpTry := 0; otpTry < 3; otpTry++ {
		stage = "等待验证码邮件"
		waitDur := 120 * time.Second
		if otpTry > 0 {
			waitDur = 60 * time.Second
		}
		log("正在处理 %s —— %s", req.Email, stage)
		code := d.WaitCode(ctx, req.OrderID, waitDur)
		if code == "" || (otpTry > 0 && code == lastCode) {
			if otpTry < 2 {
				log("%s 2 分钟内未收到新验证码，尝试重新发送验证码邮件…", req.Email)
				if serr := s.SendOTP(ctx); serr != nil {
					return nil, wrap("发送验证码", serr)
				}
				code = d.WaitCode(ctx, req.OrderID, 60*time.Second)
			}
			if code == "" {
				return nil, wrap(stage, errNoCode)
			}
		}
		lastCode = code
		log("%s 收到验证码 %s", req.Email, code)

		stage = "校验验证码"
		page, err = s.ValidateOTP(ctx, code)
		if err == nil {
			break
		}
		lowErr := strings.ToLower(err.Error())
		if otpTry < 2 && (strings.Contains(lowErr, "wrong code") || strings.Contains(lowErr, "http 401")) {
			log("%s 验证码 %s 校验失败（Wrong code），尝试获取最新验证码重试（第 %d/2 次）…", req.Email, code, otpTry+1)
			if otpTry == 1 {
				// 第二次仍错，主动重发一封新验证码邮件
				_ = s.SendOTP(ctx)
			}
			continue
		}
		return nil, wrap(stage, err)
	}
	log("%s 校验通过（%s）", req.Email, page)
	humanPause(ctx, 1500, 3500)

	stage = "建档"
	name := randomNameForRegion(netx.RegionOf(s.proxy))
	birth := randomBirthdate()
	cb, err := s.CreateAccount(ctx, name, birth)
	if err != nil {
		return nil, wrap(stage, err)
	}
	log("%s 建档成功，姓名 %s", req.Email, name)

	stage = "回调取票据"
	token, err := s.Callback(ctx, cb)
	if err != nil {
		return nil, wrap(stage, err)
	}
	if token == "" {
		return nil, wrap(stage, errors.New("回调后没拿到登录态"))
	}

	res := &Result{Email: req.Email, Name: name, Birthdate: birth, Token: token, FPJSON: s.Profile.Marshal()}

	if pwRegistered {
		res.Password = prePassword
		res.HasPassword = true
		log("%s 建档完成（注册阶段已设密码，免二次收码）", req.Email)
	} else if req.SetPassword {
		humanPause(ctx, 900, 2200)
		stage = "写入密码"
		password := randomPassword()
		log("%s 开户成功，开始写入密码", req.Email)
		var fresh string
		var ok bool
		for pwTry := 0; pwTry < 2; pwTry++ {
			if pwTry > 0 {
				log("%s 写入密码失败，第 %d/1 次重试…", req.Email, pwTry)
				humanPause(ctx, 1200, 2400)
			}
			if d.MarkNext != nil {
				d.MarkNext(ctx, req.OrderID)
			}
			fresh, ok = s.SetPassword(ctx, req.Email, password, func() string {
				return d.WaitCode(ctx, req.OrderID, 180*time.Second)
			})
			if ok {
				break
			}
		}
		if !ok {
			log("%s 密码写入失败，账号按免密保存", req.Email)
			// 趁注册刚完成，兜底直接绑一次 2FA；失败则走 1 次邮箱验证码重登重试
			if req.EnableMFA || !req.SaveSession {
				stage = "兜底绑双因子"
				if secret, merr := enableMFAWithReauth(ctx, s, d, req, res); merr == nil && secret != "" {
					res.Secret = secret
					log("%s 免密兜底绑定双因子成功", req.Email)
				} else if merr != nil {
					log("%s 免密兜底绑定双因子失败：%v", req.Email, merr)
				}
			}
		} else {
			res.Password = password
			res.HasPassword = true
			if fresh != "" {
				res.Token = fresh
			}
			log("%s 密码已写入", req.Email)

			if req.EnableMFA {
				stage = "绑双因子"
				secret, err := enableMFAWithReauth(ctx, s, d, req, res)
				if err != nil {
					log("%s 绑双因子失败：%v（已入失败页）", req.Email, err)
				} else {
					res.Secret = secret
					log("%s 双因子已绑定", req.Email)
				}
			}
		}
	}

	// 仅在不需要异步绑 2FA（或已同步绑完 2FA）时在注册阶段直接存会话；
	// 否则留到 Q5 绑完 2FA 后再换取带 2FA 认证的长效会话，避免绑 2FA 后旧会话被吊销报 401。
	if req.SaveSession || req.EnableMFA {
		sessCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
		code, raw, serr := s.Fetch(sessCtx, "https://chatgpt.com/api/auth/session")
		cancel()
		if serr == nil && code == 200 && len(raw) > 0 {
			var parsed struct {
				AccessToken string `json:"accessToken"`
			}
			if json.Unmarshal(raw, &parsed) == nil && strings.TrimSpace(parsed.AccessToken) != "" {
				res.SessionJSON = string(raw)
				res.Token = strings.TrimSpace(parsed.AccessToken)
				log("%s 已自动保存登录会话（Session）", req.Email)
			}
		}
	}
	return res, nil
}

func enableMFAWithReauth(ctx context.Context, s *Session, d Deps, req Request, res *Result) (string, error) {
	secret, err := EnableMFA(ctx, s, res.Token)
	if err == nil && secret != "" {
		return secret, nil
	}
	log := d.Log
	if res.HasPassword && res.Password != "" {
		log("%s 绑双因子失败（%v），尝试账号+密码重登后重试 1 次…", req.Email, err)
		tok, lerr := PasswordLogin(ctx, s, req.Email, res.Password)
		if lerr != nil || tok == "" {
			if lerr == nil {
				lerr = errors.New("重登后未拿到令牌")
			}
			return "", fmt.Errorf("%v（密码重登失败: %v）", err, lerr)
		}
		res.Token = tok
		return EnableMFA(ctx, s, res.Token)
	}
	if d.WaitCode == nil {
		return "", err
	}
	log("%s 绑双因子失败（%v），尝试账号+邮箱验证码重登后重试 1 次…", req.Email, err)
	if berr := s.Bootstrap(ctx, req.Email); berr != nil {
		return "", fmt.Errorf("%v（验证码重登打开页面失败: %v）", err, berr)
	}
	if d.MarkNext != nil {
		d.MarkNext(ctx, req.OrderID)
	}
	if serr := s.SendOTP(ctx); serr != nil {
		return "", fmt.Errorf("%v（验证码重登发码失败: %v）", err, serr)
	}
	code := d.WaitCode(ctx, req.OrderID, 120*time.Second)
	if code == "" {
		return "", fmt.Errorf("%v（验证码重登超时未收到验证码）", err)
	}
	if _, verr := s.ValidateOTP(ctx, code); verr != nil {
		return "", fmt.Errorf("%v（验证码重登校验失败: %v）", err, verr)
	}
	tok, cerr := s.SessionToken(ctx)
	if cerr != nil || tok == "" {
		if cerr == nil {
			cerr = errors.New("重登后未拿到令牌")
		}
		return "", fmt.Errorf("%v（验证码重登取令牌失败: %v）", err, cerr)
	}
	res.Token = tok
	return EnableMFA(ctx, s, res.Token)
}

func wrap(stage string, err error) error {
	if errors.Is(err, ErrBlocked) {
		return fmt.Errorf("%s: %w", stage, err)
	}
	return fmt.Errorf("%s: %v", stage, err)
}

// humanPause 模拟真实用户填表与点击的随机停顿（响应 ctx 取消）。
func humanPause(ctx context.Context, minMs, maxMs int) {
	if maxMs <= minMs {
		maxMs = minMs + 1
	}
	d := time.Duration(minMs+randInt(maxMs-minMs)) * time.Millisecond
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

type namePool struct {
	first []string
	last  []string
}

var (
	enNames = namePool{
		first: []string{
			"Daniel", "Michael", "Matthew", "David", "Andrew", "Joshua", "Ryan", "Nathan", "Samuel", "Benjamin",
			"Christopher", "Jonathan", "Nicholas", "Tyler", "Brandon", "Kevin", "Justin", "Austin", "Dylan", "Caleb",
			"Hannah", "Emily", "Sarah", "Jessica", "Ashley", "Rachel", "Lauren", "Megan", "Chloe", "Grace",
			"Natalie", "Victoria", "Claire", "Audrey", "Sophia", "Madison", "Abigail", "Olivia", "Emma", "Maya",
		},
		last: []string{
			"Carter", "Brooks", "Bennett", "Parker", "Foster", "Reed", "Morgan", "Cooper", "Howard", "Ward",
			"Turner", "Collins", "Stewart", "Morris", "Rogers", "Cook", "Bailey", "Bell", "Murphy", "Rivera",
			"Richardson", "Cox", "Gray", "James", "Watson", "Kelly", "Sanders", "Price", "Wood", "Barnes",
			"Ross", "Henderson", "Coleman", "Jenkins", "Perry", "Powell", "Long", "Patterson", "Hughes", "Flores",
		},
	}
	brNames = namePool{
		first: []string{
			"Lucas", "Gabriel", "Mateus", "Rafael", "Pedro", "Bruno", "Felipe", "Thiago", "Gustavo", "Leonardo",
			"Rodrigo", "Diego", "Henrique", "Caio", "Vinicius", "Daniel", "Eduardo", "Guilherme", "Marcelo", "Andre",
			"Mariana", "Camila", "Beatriz", "Larissa", "Fernanda", "Amanda", "Juliana", "Leticia", "Gabriela", "Isabela",
			"Carolina", "Bianca", "Vitoria", "Helena", "Bruna", "Rafaela", "Luiza", "Patricia", "Renata", "Aline",
		},
		last: []string{
			"Silva", "Santos", "Oliveira", "Souza", "Rodrigues", "Ferreira", "Alves", "Pereira", "Lima", "Gomes",
			"Costa", "Ribeiro", "Martins", "Carvalho", "Almeida", "Lopes", "Soares", "Fernandes", "Vieira", "Barbosa",
			"Rocha", "Dias", "Nascimento", "Andrade", "Moreira", "Nunes", "Marques", "Machado", "Mendes", "Freitas",
		},
	}
	jpNames = namePool{
		first: []string{
			"Kenji", "Yuki", "Haruto", "Ren", "Sota", "Daiki", "Kaito", "Riku", "Takumi", "Shota",
			"Yuto", "Kenta", "Naoki", "Taro", "Ryota", "Hina", "Yui", "Aoi", "Sakura", "Mio",
			"Rin", "Mei", "Akari", "Koharu", "Nana", "Rina", "Ayaka", "Haruka", "Yuna", "Mina",
		},
		last: []string{
			"Sato", "Suzuki", "Takahashi", "Tanaka", "Watanabe", "Ito", "Yamamoto", "Nakamura", "Kobayashi", "Kato",
			"Yoshida", "Yamada", "Sasaki", "Yamaguchi", "Matsumoto", "Inoue", "Kimura", "Hayashi", "Shimizu", "Saito",
			"Mori", "Ikeda", "Hashimoto", "Ishikawa", "Ogawa",
		},
	}
	esNames = namePool{
		first: []string{
			"Alejandro", "Carlos", "Diego", "Javier", "Miguel", "Fernando", "Sergio", "Pablo", "Andres", "Mateo",
			"Lucia", "Sofia", "Valentina", "Camila", "Elena", "Paula", "Carmen", "Laura", "Andrea", "Natalia",
		},
		last: []string{
			"Garcia", "Martinez", "Lopez", "Gonzalez", "Hernandez", "Perez", "Sanchez", "Ramirez", "Torres", "Flores",
			"Vargas", "Castro", "Morales", "Ortega", "Delgado", "Mendoza", "Rojas", "Navarro", "Romero", "Ruiz",
		},
	}
	deNames = namePool{
		first: []string{
			"Lukas", "Leon", "Jonas", "Felix", "Maximilian", "Paul", "Tim", "Niklas", "Julian", "Tobias",
			"Hannah", "Lea", "Anna", "Lena", "Marie", "Sophie", "Julia", "Laura", "Lisa", "Katharina",
		},
		last: []string{
			"Mueller", "Schmidt", "Schneider", "Fischer", "Weber", "Meyer", "Wagner", "Becker", "Schulz", "Hoffmann",
			"Schaefer", "Koch", "Bauer", "Richter", "Klein", "Wolf", "Schroeder", "Neumann", "Schwarz", "Zimmermann",
		},
	}
	frNames = namePool{
		first: []string{
			"Lucas", "Hugo", "Louis", "Gabriel", "Arthur", "Jules", "Leo", "Nathan", "Thomas", "Antoine",
			"Emma", "Louise", "Jade", "Alice", "Chloe", "Lina", "Manon", "Camille", "Sarah", "Clara",
		},
		last: []string{
			"Martin", "Bernard", "Dubois", "Thomas", "Robert", "Richard", "Petit", "Durand", "Leroy", "Moreau",
			"Simon", "Laurent", "Lefebvre", "Michel", "Garcia", "David", "Bertrand", "Roux", "Vincent", "Fournier",
		},
	}
	inNames = namePool{
		first: []string{
			"Aarav", "Rohan", "Arjun", "Aditya", "Vikram", "Rahul", "Siddharth", "Karan", "Nikhil", "Pranav",
			"Varun", "Amit", "Rajesh", "Suresh", "Deepak", "Ankit", "Gaurav", "Harsh", "Dev", "Ishaan",
			"Priya", "Ananya", "Neha", "Pooja", "Kavya", "Shreya", "Divya", "Aditi", "Riya", "Sneha",
			"Meera", "Aisha", "Nisha", "Tanvi", "Kriti",
		},
		last: []string{
			"Sharma", "Patel", "Verma", "Gupta", "Singh", "Kumar", "Mehta", "Joshi", "Nair", "Reddy",
			"Iyer", "Rao", "Kapoor", "Malhotra", "Bhatia", "Agarwal", "Desai", "Kulkarni", "Jain", "Choudhary",
			"Das", "Banerjee", "Chatterjee", "Bose", "Menon", "Pillai", "Sinha", "Mishra", "Tiwari", "Pandey",
		},
	}
)

func randomName() string {
	return randomNameForRegion("")
}

func randomNameForRegion(region string) string {
	var pool namePool
	switch strings.ToUpper(strings.TrimSpace(region)) {
	case "BR":
		pool = brNames
	case "JP":
		pool = jpNames
	case "ES", "MX", "AR", "CL", "CO":
		pool = esNames
	case "DE", "AT", "CH":
		pool = deNames
	case "FR":
		pool = frNames
	case "IN":
		pool = inNames
	default:
		pool = enNames
	}
	return pickStr(pool.first) + " " + pickStr(pool.last)
}

func randomBirthdate() string {
	return fmt.Sprintf("%04d-%02d-%02d", 1985+randInt(20), 1+randInt(12), 1+randInt(28))
}

func randomPassword() string {
	const all = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	var b strings.Builder
	for i := 0; i < 14; i++ {
		b.WriteByte(all[randInt(len(all))])
	}
	b.WriteByte("ABCDEFGHIJKLMNOPQRSTUVWXYZ"[randInt(26)])
	b.WriteByte("0123456789"[randInt(10)])
	return b.String()
}

func pickStr(list []string) string { return list[randInt(len(list))] }

func randInt(n int) int {
	if n <= 0 {
		return 0
	}
	v, err := rand.Int(rand.Reader, big.NewInt(int64(n)))
	if err != nil {
		return 0
	}
	return int(v.Int64())
}

// ProfileOf 暴露会话指纹，测试用。
func (s *Session) ProfileOf() fingerprint.Profile { return s.Profile }

// SetToken 记住外部带来的登录态（导入已有账号时用）。
func (s *Session) SetToken(token string) { s.token = token }
