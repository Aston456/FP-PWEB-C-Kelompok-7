package itinerary

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type DailyForecast struct {
	Date        string  `json:"date"`
	TempMaxC    float64 `json:"temp_max_c"`
	TempMinC    float64 `json:"temp_min_c"`
	WeatherCode int     `json:"weather_code"`
	Summary     string  `json:"summary"`
}

type WeatherResult struct {
	City        string          `json:"city"`
	CountryCode string          `json:"country_code"`
	TempC       float64         `json:"temp_c"`
	WindKmh     float64         `json:"wind_kmh"`
	WeatherCode int             `json:"weather_code"`
	Summary     string          `json:"summary"`
	Forecast    []DailyForecast `json:"forecast"`
	Source      string          `json:"source"`
}

type geoCandidate struct {
	Name        string  `json:"name"`
	CountryCode string  `json:"country_code"`
	Latitude    float64 `json:"latitude"`
	Longitude   float64 `json:"longitude"`
}

func weatherDesc(code int) string {
	switch code {
	case 0:
		return "Cerah"
	case 1, 2, 3:
		return "Cerah Berawan / Berawan"
	case 45, 48:
		return "Berkabut"
	case 51, 53, 55, 61, 63, 65:
		return "Hujan"
	case 71, 73, 75:
		return "Salju"
	case 80, 81, 82:
		return "Hujan Lokal"
	case 95, 96, 99:
		return "Badai Petir"
	default:
		return "Cuaca Bervariasi"
	}
}

func geocodeCity(client *http.Client, name string) ([]geoCandidate, error) {
	geoURL := fmt.Sprintf(
		"https://geocoding-api.open-meteo.com/v1/search?name=%s&count=5&language=id&format=json",
		url.QueryEscape(strings.TrimSpace(name)),
	)
	geoResp, err := client.Get(geoURL)
	if err != nil {
		return nil, err
	}
	defer geoResp.Body.Close()

	var geoData struct {
		Results []geoCandidate `json:"results"`
	}
	if err := json.NewDecoder(geoResp.Body).Decode(&geoData); err != nil {
		return nil, err
	}
	return geoData.Results, nil
}

func FetchWeather(city, countryCode string) (WeatherResult, error) {
	client := &http.Client{Timeout: 6 * time.Second}

	cleanCity := strings.TrimSpace(city)
	results, err := geocodeCity(client, cleanCity)
	if err != nil {
		return WeatherResult{}, err
	}
	if len(results) == 0 && !strings.HasPrefix(strings.ToLower(cleanCity), "kota ") {
		results, err = geocodeCity(client, "Kota "+cleanCity)
		if err != nil {
			return WeatherResult{}, err
		}
	}
	if len(results) == 0 {
		return WeatherResult{}, fmt.Errorf("lokasi '%s' tidak ditemukan", city)
	}

	loc := results[0]
	if countryCode != "" {
		upperCC := strings.ToUpper(strings.TrimSpace(countryCode))
		for _, r := range results {
			if strings.EqualFold(r.CountryCode, upperCC) {
				loc = r
				break
			}
		}
	}

	fcURL := fmt.Sprintf(
		"https://api.open-meteo.com/v1/forecast?latitude=%.4f&longitude=%.4f&current_weather=true&daily=weathercode,temperature_2m_max,temperature_2m_min&timezone=auto&forecast_days=5",
		loc.Latitude, loc.Longitude,
	)
	fcResp, err := client.Get(fcURL)
	if err != nil {
		return WeatherResult{}, err
	}
	defer fcResp.Body.Close()

	var fcData struct {
		CurrentWeather struct {
			Temperature float64 `json:"temperature"`
			WindSpeed   float64 `json:"windspeed"`
			WeatherCode int     `json:"weathercode"`
		} `json:"current_weather"`
		Daily struct {
			Time        []string  `json:"time"`
			WeatherCode []int     `json:"weathercode"`
			TempMax     []float64 `json:"temperature_2m_max"`
			TempMin     []float64 `json:"temperature_2m_min"`
		} `json:"daily"`
	}
	if err := json.NewDecoder(fcResp.Body).Decode(&fcData); err != nil {
		return WeatherResult{}, err
	}

	var daily []DailyForecast
	for i := range fcData.Daily.Time {
		var code int
		if i < len(fcData.Daily.WeatherCode) {
			code = fcData.Daily.WeatherCode[i]
		}
		var tmax, tmin float64
		if i < len(fcData.Daily.TempMax) {
			tmax = fcData.Daily.TempMax[i]
		}
		if i < len(fcData.Daily.TempMin) {
			tmin = fcData.Daily.TempMin[i]
		}
		daily = append(daily, DailyForecast{
			Date:        fcData.Daily.Time[i],
			TempMaxC:    tmax,
			TempMinC:    tmin,
			WeatherCode: code,
			Summary:     weatherDesc(code),
		})
	}

	cc := loc.CountryCode
	if cc == "" {
		cc = countryCode
	}

	return WeatherResult{
		City:        loc.Name,
		CountryCode: cc,
		TempC:       fcData.CurrentWeather.Temperature,
		WindKmh:     fcData.CurrentWeather.WindSpeed,
		WeatherCode: fcData.CurrentWeather.WeatherCode,
		Summary:     weatherDesc(fcData.CurrentWeather.WeatherCode),
		Forecast:    daily,
		Source:      "open-meteo",
	}, nil
}