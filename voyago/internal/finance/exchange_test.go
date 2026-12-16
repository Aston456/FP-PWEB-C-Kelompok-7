package finance

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// rateServer meniru API Frankfurter: mencatat jumlah panggilan dan path terakhir.
type rateServer struct {
	*httptest.Server
	hits   int32
	path   atomic.Value
	status atomic.Int32
	body   atomic.Value
}

func newRateServer(status int, body string) *rateServer {
	rs := &rateServer{}
	rs.status.Store(int32(status))
	rs.body.Store(body)
	rs.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&rs.hits, 1)
		rs.path.Store(r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(int(rs.status.Load()))
		_, _ = io.WriteString(w, rs.body.Load().(string))
	}))
	return rs
}

func (rs *rateServer) calls() int { return int(atomic.LoadInt32(&rs.hits)) }

func clientFor(rs *rateServer) *ExchangeClient {
	c := NewExchangeClient()
	c.baseURL = rs.URL
	return c
}

func TestExchangeRateParsesAndCaches(t *testing.T) {
	rs := newRateServer(200, `{"rate":16250.5}`)
	defer rs.Close()
	c := clientFor(rs)

	for i := 0; i < 2; i++ {
		got, err := c.Rate(context.Background(), "usd", " IDR ")
		if err != nil || got != 16250.5 {
			t.Fatalf("rate = %v, err = %v", got, err)
		}
	}
	if rs.calls() != 1 {
		t.Fatalf("panggilan kedua seharusnya dari cache, API dipanggil %d kali", rs.calls())
	}
	if p := rs.path.Load(); p != "/rate/usd/idr" {
		t.Fatalf("path permintaan salah: %v", p)
	}
}

func TestExchangeRejectsUnsupportedCurrency(t *testing.T) {
	rs := newRateServer(200, `{"rate":1}`)
	defer rs.Close()
	c := clientFor(rs)

	for _, pair := range [][2]string{{"USD", "XXX"}, {"", "IDR"}, {"usd/../x", "IDR"}, {"USD", "IDR?x=1"}} {
		_, err := c.Rate(context.Background(), pair[0], pair[1])
		var ve ValidationError
		if !errors.As(err, &ve) {
			t.Fatalf("%v seharusnya ValidationError, dapat: %v", pair, err)
		}
	}
	if rs.calls() != 0 {
		t.Fatal("input tidak valid tidak boleh sampai ke API")
	}
}

func TestExchangeSameCurrency(t *testing.T) {
	rs := newRateServer(200, `{"rate":2}`)
	defer rs.Close()
	got, err := clientFor(rs).Rate(context.Background(), "IDR", "idr")
	if err != nil || got != 1 || rs.calls() != 0 {
		t.Fatalf("mata uang sama seharusnya 1 tanpa panggilan API: %v %v %d", got, err, rs.calls())
	}
}

func TestExchangeErrors(t *testing.T) {
	cases := map[string]struct {
		status int
		body   string
	}{
		"status 500":     {500, `{"message":"boom"}`},
		"status 422":     {422, `{"status":422,"message":"invalid currency"}`},
		"json rusak":     {200, `bukan json`},
		"rate nol":       {200, `{"rate":0}`},
		"rate negatif":   {200, `{"rate":-3}`},
		"rate tak ada":   {200, `{}`},
		"respons kosong": {200, ``},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			rs := newRateServer(tc.status, tc.body)
			defer rs.Close()
			if _, err := clientFor(rs).Rate(context.Background(), "USD", "IDR"); err == nil {
				t.Fatal("seharusnya error")
			}
		})
	}
}

func TestExchangeStaleOnError(t *testing.T) {
	rs := newRateServer(200, `{"rate":16000}`)
	defer rs.Close()
	c := clientFor(rs)
	base := time.Now()
	c.now = func() time.Time { return base }

	if _, err := c.Rate(context.Background(), "USD", "IDR"); err != nil {
		t.Fatal(err)
	}
	// 2 jam kemudian cache kedaluwarsa, tetapi API sedang gagal -> pakai kurs lama.
	c.now = func() time.Time { return base.Add(2 * time.Hour) }
	rs.status.Store(500)
	got, err := c.Rate(context.Background(), "USD", "IDR")
	if err != nil || got != 16000 {
		t.Fatalf("seharusnya memakai kurs lama dari cache: %v %v", got, err)
	}
	// Pasangan yang belum pernah diambil tetap error saat API gagal.
	if _, err := c.Rate(context.Background(), "EUR", "IDR"); err == nil {
		t.Fatal("tanpa cache dan API gagal seharusnya error")
	}
}

// ---------- Integrasi ke Service & HTTP ----------

type fakeRates map[string]float64

func (f fakeRates) Rate(_ context.Context, from, to string) (float64, error) {
	if v, ok := f[from+"/"+to]; ok {
		return v, nil
	}
	return 0, errors.New("kurs tidak ada")
}

func TestBudgetSpentConvertsCurrencies(t *testing.T) {
	ctx := context.Background()
	svc, _ := newTestService()
	svc.Rates = fakeRates{"USD/IDR": 16000}

	if _, err := svc.SaveBudget(ctx, 1, 1, RoleOwner, BudgetInput{Category: "total", Amount: 1000000, Currency: "IDR"}); err != nil {
		t.Fatal(err)
	}
	idr := validInput() // transport, IDR 150.000
	usd := validInput()
	usd.Currency, usd.Amount = "USD", 10 // 10 USD x 16.000 = 160.000 IDR
	for _, in := range []CreateInput{idr, usd} {
		if _, err := svc.Create(ctx, 1, 2, in); err != nil {
			t.Fatal(err)
		}
	}

	budgets, err := svc.ListBudgets(ctx, 1)
	if err != nil || len(budgets) != 1 {
		t.Fatalf("budgets = %+v, err = %v", budgets, err)
	}
	if b := budgets[0]; b.Spent != 310000 || b.SpentPartial {
		t.Fatalf("spent seharusnya 310000 tanpa partial, dapat %+v", b)
	}

	// Tanpa penyedia kurs: yang beda mata uang tidak dihitung dan ditandai partial.
	svc.Rates = nil
	budgets, _ = svc.ListBudgets(ctx, 1)
	if b := budgets[0]; b.Spent != 150000 || !b.SpentPartial {
		t.Fatalf("tanpa kurs: spent 150000 + partial, dapat %+v", b)
	}

	// Kurs gagal untuk satu pasangan: ditandai partial, bukan error.
	svc.Rates = fakeRates{}
	budgets, err = svc.ListBudgets(ctx, 1)
	if err != nil || !budgets[0].SpentPartial {
		t.Fatalf("kurs gagal seharusnya partial: %+v %v", budgets, err)
	}
}

func TestHTTPExchangeRate(t *testing.T) {
	rs := newRateServer(200, `{"rate":16250.5}`)
	defer rs.Close()

	svc, _ := newTestService()
	h := newTestServerWith(svc)

	if rec := do(h, "GET", "/api/exchange-rate?from=USD&to=IDR", "", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("belum login seharusnya 401, dapat %d", rec.Code)
	}
	if rec := do(h, "GET", "/api/exchange-rate?from=USD&to=IDR", "2", ""); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("tanpa penyedia kurs seharusnya 503, dapat %d", rec.Code)
	}

	svc.Rates = clientFor(rs)
	rec := do(h, "GET", "/api/exchange-rate?from=usd&to=idr", "2", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"rate":16250.5`) {
		t.Fatalf("status %d, body %s", rec.Code, rec.Body.String())
	}
	if rec := do(h, "GET", "/api/exchange-rate?from=USD&to=XXX", "2", ""); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("mata uang tak dikenal seharusnya 422, dapat %d", rec.Code)
	}

	rs.status.Store(500)
	svc.Rates = clientFor(rs) // client baru: cache kosong, API gagal
	if rec := do(h, "GET", "/api/exchange-rate?from=EUR&to=IDR", "2", ""); rec.Code != http.StatusBadGateway {
		t.Fatalf("API kurs gagal seharusnya 502, dapat %d", rec.Code)
	}
}
