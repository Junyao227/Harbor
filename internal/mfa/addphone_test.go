package mfa

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/chixi/harbor/internal/events"
	"github.com/chixi/harbor/internal/flow"
	"github.com/chixi/harbor/internal/smsphone"
	"github.com/chixi/harbor/internal/store"
)

type fakePhoneWorker struct {
	fakeWorker
	mu        sync.Mutex
	bindCalls int
	failFirst bool
	gotPhone  string
	gotCode   string
}

func (f *fakePhoneWorker) EnterAddPhone(ctx context.Context, email, password, totpSecret string, logf func(string, ...any)) error {
	return nil
}

func (f *fakePhoneWorker) BindPhone(ctx context.Context, email, phone string, waitCode func(context.Context, time.Duration) string, logf func(string, ...any)) error {
	f.mu.Lock()
	f.bindCalls++
	call := f.bindCalls
	fail := f.failFirst && call == 1
	f.mu.Unlock()
	if fail {
		return flow.ErrPhoneRejected
	}
	code := waitCode(ctx, 2*time.Second)
	if code == "" {
		return errors.New("empty sms code")
	}
	f.mu.Lock()
	f.gotPhone = phone
	f.gotCode = code
	f.mu.Unlock()
	return nil
}

type fakePhoneProvider struct {
	mu        sync.Mutex
	seq       int
	canceled  []string
	completed []string
}

func (p *fakePhoneProvider) Acquire(ctx context.Context, service, countryID string, minPrice, maxPrice float64) (*smsphone.Number, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.seq++
	if p.seq == 1 {
		return &smsphone.Number{ActivationID: "act-1", Phone: "+447911000001", CountryID: "16", CountryName: "英国", Service: service, Cost: 0.066}, nil
	}
	return &smsphone.Number{ActivationID: "act-2", Phone: "+48500111222", CountryID: "15", CountryName: "波兰", Service: service, Cost: 0.054}, nil
}

func (p *fakePhoneProvider) WaitCode(ctx context.Context, activationID string, timeout time.Duration) string {
	return "839201"
}

func (p *fakePhoneProvider) Complete(ctx context.Context, activationID string) {
	p.mu.Lock()
	p.completed = append(p.completed, activationID)
	p.mu.Unlock()
}

func (p *fakePhoneProvider) Cancel(ctx context.Context, activationID string) {
	p.mu.Lock()
	p.canceled = append(p.canceled, activationID)
	p.mu.Unlock()
}

func TestQ6AddPhoneWithRetryAndRefund(t *testing.T) {
	origSleep := sleepFn
	sleepFn = func(context.Context, time.Duration) {}
	defer func() { sleepFn = origSleep }()

	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	cfg := store.DefaultSettings()
	cfg.AddPhone = true
	cfg.PhoneService = "dr"
	cfg.PhoneMinPrice = 0.03
	cfg.PhoneMaxPrice = 0.09
	if err := st.PutSettings(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}

	id, err := st.InsertAccount(context.Background(), store.Account{
		Email:       "addphone@example.com",
		Password:    "Pass1234!",
		Token:       "tok-valid",
		HasPassword: true,
		MFAState:    "queued",
	})
	if err != nil {
		t.Fatal(err)
	}

	fw := &fakePhoneWorker{failFirst: true}
	fp := &fakePhoneProvider{}
	eng := &Engine{
		Store: st,
		Hub:   events.NewHub(),
		New:   func(context.Context, string) (Worker, error) { return fw, nil },
		Phone: fp,
	}

	n, err := eng.Start(context.Background(), []int64{id}, "")
	if err != nil || n != 1 {
		t.Fatalf("Start failed: n=%d err=%v", n, err)
	}
	eng.Wait()

	acc, err := st.GetAccount(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if acc.TotpSecret == "" {
		t.Fatal("expected totp_secret bound")
	}
	if acc.Phone != "+48500111222" || acc.PhoneState != "ok" || acc.PhoneCountry != "波兰" {
		t.Fatalf("unexpected phone binding: phone=%q country=%q state=%q", acc.Phone, acc.PhoneCountry, acc.PhoneState)
	}
	if len(fp.canceled) != 1 || fp.canceled[0] != "act-1" {
		t.Fatalf("expected act-1 refunded, got %v", fp.canceled)
	}
	if len(fp.completed) != 1 || fp.completed[0] != "act-2" {
		t.Fatalf("expected act-2 completed, got %v", fp.completed)
	}
}
