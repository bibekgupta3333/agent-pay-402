package catalog

import (
	"errors"
	"testing"
)

func validService() Service {
	return Service{
		ID:                "0193a0b1-1111-7000-8000-000000000001",
		Merchant:          Merchant{ID: "0193a0b0-0000-7000-8000-000000000001", Name: "Demo Data Co"},
		Name:              "Market data API",
		Description:       "Daily OHLCV for a ticker",
		Method:            "GET",
		GatewayPath:       "/paid/market-data",
		UpstreamURL:       "http://demo-merchant:9001/market-data",
		Price:             50000,
		Network:           NetworkBaseSepolia,
		Asset:             "0x036cbd53842c5426634e7929541ec2318f3dcf7e",
		PayTo:             "0x9a1b3c00000000000000000000000000000077e0",
		MaxTimeoutSeconds: 120,
	}
}

func TestValidateAcceptsSeedRow(t *testing.T) {
	if err := Validate(validService()); err != nil {
		t.Fatal(err)
	}
}

// TestValidateRejects proves each rule can fail (D-35).
func TestValidateRejects(t *testing.T) {
	cases := map[string]func(*Service){
		"bad id":          func(s *Service) { s.ID = "1" },
		"uppercase id":    func(s *Service) { s.ID = "0193A0B1-1111-7000-8000-000000000001" },
		"bad merchant id": func(s *Service) { s.Merchant.ID = "" },
		"empty name":      func(s *Service) { s.Name = "" },
		"method":          func(s *Service) { s.Method = "DELETE" },
		"gateway path":    func(s *Service) { s.GatewayPath = "paid/x" },
		"empty upstream":  func(s *Service) { s.UpstreamURL = "" },
		"zero price":      func(s *Service) { s.Price = 0 },
		"negative price":  func(s *Service) { s.Price = -1 },
		"mainnet":         func(s *Service) { s.Network = "eip155:8453" },
		"checksummed asset": func(s *Service) {
			s.Asset = "0x036CbD53842c5426634e7929541eC2318f3dCF7e"
		},
		"short pay_to":     func(s *Service) { s.PayTo = "0x9a1b" },
		"timeout too low":  func(s *Service) { s.MaxTimeoutSeconds = 9 },
		"timeout too high": func(s *Service) { s.MaxTimeoutSeconds = 601 },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			s := validService()
			mutate(&s)
			if err := Validate(s); !errors.Is(err, ErrInvalidService) {
				t.Fatalf("Validate = %v, want ErrInvalidService", err)
			}
		})
	}
}

func TestIsID(t *testing.T) {
	for s, want := range map[string]bool{
		"0193a0b1-1111-7000-8000-000000000001":  true,
		"0193a0b1-1111-7000-8000-00000000000":   false,
		"0193a0b1-1111-7000-8000-0000000000011": false,
		"not-a-uuid":                            false,
		"":                                      false,
	} {
		if got := IsID(s); got != want {
			t.Errorf("IsID(%q) = %t, want %t", s, got, want)
		}
	}
}
