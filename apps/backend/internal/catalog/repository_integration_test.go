//go:build integration

package catalog

import (
	"context"
	"errors"
	"testing"
)

func TestRepositoryListSeed(t *testing.T) {
	repo := NewPostgresRepository(migratedDB(t))
	got, err := repo.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	wantNames := []string{"Market data API", "Fundamentals API", "News API", "Sentiment API", "Premium report"}
	if len(got) != len(wantNames) {
		t.Fatalf("List returned %d services, want %d", len(got), len(wantNames))
	}
	for i, s := range got {
		if s.Name != wantNames[i] {
			t.Errorf("service %d = %q, want %q (ordered by ID)", i, s.Name, wantNames[i])
		}
		if s.Merchant.Name != "Demo Data Co" {
			t.Errorf("%s merchant = %q", s.Name, s.Merchant.Name)
		}
	}
	if want := validService(); got[0] != want {
		t.Errorf("market data row:\n got %+v\nwant %+v", got[0], want)
	}
}

func TestRepositoryGet(t *testing.T) {
	repo := NewPostgresRepository(migratedDB(t))
	ctx := context.Background()

	s, err := repo.Get(ctx, "0193a0b1-1111-7000-8000-000000000005")
	if err != nil {
		t.Fatal(err)
	}
	if s.Name != "Premium report" || s.Price != 800000 || s.GatewayPath != "/paid/premium-report" {
		t.Errorf("Get premium report = %+v", s)
	}

	for _, id := range []string{
		"0193a0b1-1111-7000-8000-000000000099", // well-formed, absent
		"not-a-uuid",                           // malformed: never reaches Postgres
		"",
	} {
		if _, err := repo.Get(ctx, id); !errors.Is(err, ErrNotFound) {
			t.Errorf("Get(%q) = %v, want ErrNotFound", id, err)
		}
	}
}

// TestRepositoryRefusesInvalidRow: a row that passes the table CHECKs but breaks a Go rule is
// refused, not served. The upstream URL has no CHECK, so emptying it is the probe (D-35).
func TestRepositoryRefusesInvalidRow(t *testing.T) {
	pool := migratedDB(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, "UPDATE services SET upstream_url = '' WHERE gateway_path = '/paid/news'"); err != nil {
		t.Fatal(err)
	}
	repo := NewPostgresRepository(pool)
	if _, err := repo.Get(ctx, "0193a0b1-1111-7000-8000-000000000003"); !errors.Is(err, ErrInvalidService) {
		t.Fatalf("Get = %v, want ErrInvalidService", err)
	}
	if _, err := repo.List(ctx); !errors.Is(err, ErrInvalidService) {
		t.Fatalf("List = %v, want ErrInvalidService", err)
	}
}
