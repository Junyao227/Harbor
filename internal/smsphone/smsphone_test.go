package smsphone

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestListOffersFilterAndSort(t *testing.T) {
	c := New("test-key")
	c.httpDo = func(ctx context.Context, rawURL string) ([]byte, error) {
		u, _ := url.Parse(rawURL)
		switch u.Query().Get("action") {
		case "getPricesV3":
			return []byte(`{
				"16": {"dr": {"2266": {"count": 278668, "price": 0.066, "provider_id": 2266}}},
				"25": {"dr": {"2266": {"count": 50000, "price": 0.054, "provider_id": 2266}, "2495": {"count": 7625, "price": 0.054, "provider_id": 2495}}},
				"15": {"dr": {"2266": {"count": 24642, "price": 0.054, "provider_id": 2266}}},
				"46": {"dr": {"2750": {"count": 206738, "price": 1.51, "provider_id": 2750}}},
				"99": {"dr": {"2266": {"count": 0, "price": 0.04, "provider_id": 2266}}}
			}`), nil
		case "getPricesV2":
			return []byte(`{
				"16": {"dr": {"0.066": 278668}},
				"25": {"dr": {"0.054": 57625}},
				"15": {"dr": {"0.054": 24642}},
				"46": {"dr": {"1.51": 206738}},
				"99": {"dr": {"0.04": 0}}
			}`), nil
		case "getPrices":
			return []byte(`{
				"16": {"dr": {"cost": 0.066, "count": 278668}},
				"25": {"dr": {"cost": 0.054, "count": 57625}},
				"15": {"dr": {"cost": 0.054, "count": 24642}},
				"46": {"dr": {"cost": 1.51, "count": 206738}},
				"99": {"dr": {"cost": 0.04, "count": 0}}
			}`), nil
		case "getCountries":
			return []byte(`{
				"16": {"id":"16","eng":"United Kingdom","chn":"英国"},
				"25": {"id":"25","eng":"Lao People's","chn":"老挝"},
				"15": {"id":"15","eng":"Poland","chn":"波兰"}
			}`), nil
		case "getServicesList":
			return []byte(`{"status":"success","services":[{"code":"dr","name":"OpenAI (ChatGPT)"}]}`), nil
		}
		return nil, nil
	}

	offers, err := c.ListOffers(context.Background(), "dr", 0.03, 0.09)
	if err != nil {
		t.Fatalf("ListOffers err: %v", err)
	}
	if len(offers) != 3 {
		t.Fatalf("expected 3 offers in [0.03, 0.09] with stock>0, got %d: %+v", len(offers), offers)
	}
	if offers[0].CountryID != "25" || offers[1].CountryID != "15" || offers[2].CountryID != "16" {
		t.Fatalf("unexpected sort order: %+v", offers)
	}
	if offers[0].ServiceName != "OpenAI (ChatGPT)" || offers[2].CountryZh != "英国" {
		t.Fatalf("unexpected metadata: %+v", offers)
	}
}

func TestAcquireAndWaitCode(t *testing.T) {
	c := New("test-key")
	polls := 0
	c.httpDo = func(ctx context.Context, rawURL string) ([]byte, error) {
		u, _ := url.Parse(rawURL)
		switch u.Query().Get("action") {
		case "getNumberV2":
			return []byte(`{"activationId":"998877","phoneNumber":"447911123456","activationCost":0.066}`), nil
		case "getNumber":
			return []byte("ACCESS_NUMBER:998877:447911123456"), nil
		case "getStatus":
			polls++
			if polls == 1 {
				return []byte("STATUS_WAIT_CODE"), nil
			}
			return []byte("STATUS_OK:Your OpenAI code is 519204"), nil
		case "setStatus":
			return []byte("ACCESS_ACTIVATION"), nil
		}
		return nil, nil
	}

	num, err := c.Acquire(context.Background(), "dr", "16", 0.03, 0.09)
	if err != nil {
		t.Fatalf("Acquire err: %v", err)
	}
	if num.ActivationID != "998877" || num.Phone != "+447911123456" {
		t.Fatalf("unexpected num: %+v", num)
	}

	code := c.WaitCode(context.Background(), num.ActivationID, 6*time.Second)
	if code != "519204" {
		t.Fatalf("expected 519204, got %q", code)
	}
	c.Complete(context.Background(), num.ActivationID)
	if !strings.HasPrefix(num.Phone, "+") {
		t.Fatal("expected E.164 phone")
	}
}
