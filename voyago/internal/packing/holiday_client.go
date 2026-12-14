package packing

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

type Holiday struct {
	Date        string `json:"date"`
	LocalName   string `json:"localName"`
	Name        string `json:"name"`
	CountryCode string `json:"countryCode"`
	Global      bool   `json:"global"`
}

type HolidayClient struct {
	httpClient *http.Client
	baseURL    string
}

func NewHolidayClient() *HolidayClient {
	return &HolidayClient{httpClient: &http.Client{Timeout: 8 * time.Second}, baseURL: "https://date.nager.at/api/v3"}
}

// PublicHolidays mengambil hari libur nasional Nager.Date lalu menyaring sesuai periode trip.
func (c *HolidayClient) PublicHolidays(ctx context.Context, countryCode, startDate, endDate string) ([]Holiday, error) {
	countryCode = strings.ToUpper(strings.TrimSpace(countryCode))
	start, err := time.Parse("2006-01-02", startDate)
	if err != nil {
		return nil, fmt.Errorf("tanggal mulai tidak valid")
	}
	end, err := time.Parse("2006-01-02", endDate)
	if err != nil || end.Before(start) {
		return nil, fmt.Errorf("tanggal selesai tidak valid")
	}
	if len(countryCode) != 2 {
		return nil, fmt.Errorf("kode negara harus 2 huruf")
	}
	all := make([]Holiday, 0)
	for year := start.Year(); year <= end.Year(); year++ {
		url := fmt.Sprintf("%s/PublicHolidays/%d/%s", c.baseURL, year, countryCode)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return nil, err
		}
		resp, err := c.httpClient.Do(req)
		if err != nil {
			return nil, fmt.Errorf("gagal menghubungi API hari libur: %w", err)
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			return nil, fmt.Errorf("API hari libur mengembalikan status %d", resp.StatusCode)
		}
		var holidays []Holiday
		err = json.NewDecoder(resp.Body).Decode(&holidays)
		resp.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("gagal membaca data hari libur")
		}
		for _, h := range holidays {
			d, parseErr := time.Parse("2006-01-02", h.Date)
			if parseErr == nil && !d.Before(start) && !d.After(end) {
				all = append(all, h)
			}
		}
	}
	return all, nil
}
