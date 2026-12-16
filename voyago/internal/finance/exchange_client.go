package finance

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	rateCacheTTL = time.Hour // kurs harian tidak perlu diambil ulang tiap request
	maxRateBody  = 64 << 10  // batas ukuran respons API: 64 KB
)

type cachedRate struct {
	rate      float64
	fetchedAt time.Time
}

// ExchangeClient mengambil kurs dari Frankfurter (https://frankfurter.dev, tanpa API key).
// Hasilnya di-cache 1 jam; jika API sedang gagal, kurs lama dari cache tetap dipakai.
type ExchangeClient struct {
	httpClient *http.Client
	baseURL    string
	ttl        time.Duration
	now        func() time.Time

	mu    sync.Mutex
	cache map[string]cachedRate
}

func NewExchangeClient() *ExchangeClient {
	return &ExchangeClient{
		httpClient: &http.Client{Timeout: 8 * time.Second},
		baseURL:    "https://api.frankfurter.dev/v2",
		ttl:        rateCacheTTL,
		now:        time.Now,
		cache:      map[string]cachedRate{},
	}
}

// Rate mengembalikan nilai 1 satuan `from` dalam `to`. Kode mata uang dicek ke
// whitelist (allowedCurrencies) sebelum masuk ke URL, jadi input pengguna tidak
// bisa menyisipkan path atau parameter lain ke permintaan keluar.
func (c *ExchangeClient) Rate(ctx context.Context, from, to string) (float64, error) {
	from = strings.ToUpper(strings.TrimSpace(from))
	to = strings.ToUpper(strings.TrimSpace(to))
	if !allowedCurrencies[from] || !allowedCurrencies[to] {
		return 0, invalid("mata uang tidak didukung")
	}
	if from == to {
		return 1, nil
	}

	key := from + "/" + to
	c.mu.Lock()
	cached, ok := c.cache[key]
	c.mu.Unlock()
	if ok && c.now().Sub(cached.fetchedAt) < c.ttl {
		return cached.rate, nil
	}

	rate, err := c.fetch(ctx, from, to)
	if err != nil {
		if ok {
			return cached.rate, nil // API gagal: pakai kurs lama daripada gagal total
		}
		return 0, err
	}

	c.mu.Lock()
	c.cache[key] = cachedRate{rate: rate, fetchedAt: c.now()}
	c.mu.Unlock()
	return rate, nil
}

func (c *ExchangeClient) fetch(ctx context.Context, from, to string) (float64, error) {
	url := fmt.Sprintf("%s/rate/%s/%s", c.baseURL, strings.ToLower(from), strings.ToLower(to))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return 0, fmt.Errorf("gagal menghubungi API kurs: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("API kurs mengembalikan status %d", resp.StatusCode)
	}
	var out struct {
		Rate float64 `json:"rate"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxRateBody)).Decode(&out); err != nil {
		return 0, fmt.Errorf("gagal membaca data kurs: %w", err)
	}
	if out.Rate <= 0 {
		return 0, fmt.Errorf("kurs dari API tidak valid")
	}
	return out.Rate, nil
}
