package main

import (
	"fmt"
	"html/template"
	"log"
	"net/http"
	"strings"
	"time"

	"voyago/internal/core"
	"voyago/internal/finance"
	"voyago/internal/itinerary"
	"voyago/internal/packing"
)

func formatAngka(n float64) string {
	str := fmt.Sprintf("%.0f", n)
	isNegative := false
	if strings.HasPrefix(str, "-") {
		isNegative = true
		str = str[1:]
	}

	var result []string
	for len(str) > 3 {
		result = append([]string{str[len(str)-3:]}, result...)
		str = str[:len(str)-3]
	}
	if len(str) > 0 {
		result = append([]string{str}, result...)
	}

	formatted := strings.Join(result, ".")
	if isNegative {
		return "-" + formatted
	}
	return formatted
}

var tpl = template.Must(
	template.New("").Funcs(template.FuncMap{
		"inc":         func(i int) int { return i + 1 },
		"formatAngka": formatAngka,
	}).ParseGlob("templates/*.html"))

func toCoreSession(s Session) core.SessionInfo {
	return core.SessionInfo{
		UserID: s.UserID,
		Name:   s.Name,
		Role:   s.Role,
		CSRF:   s.CSRF,
	}
}

func wrapProtected(fn func(w http.ResponseWriter, r *http.Request, s core.SessionInfo)) protectedHandler {
	return func(w http.ResponseWriter, r *http.Request, s Session) {
		fn(w, r, toCoreSession(s))
	}
}

func wrapPacking(fn func(w http.ResponseWriter, r *http.Request, s packing.SessionInfo)) protectedHandler {
	return func(w http.ResponseWriter, r *http.Request, s Session) {
		fn(w, r, packing.SessionInfo{
			UserID: s.UserID,
			Name:   s.Name,
			Role:   s.Role,
			CSRF:   s.CSRF,
		})
	}
}

// financeUserID: identitas user HANYA dari session login, tidak pernah dari body/query.
func financeUserID(r *http.Request) (int64, bool) {
	s, ok := currentSession(r)
	if !ok || s.UserID <= 0 {
		return 0, false
	}
	return int64(s.UserID), true
}

// financeAuth: wajib login + cek CSRF untuk POST/PUT/DELETE, balasan berbentuk JSON.
func financeAuth(next http.Handler) http.Handler {
	return apiRequireLogin(func(w http.ResponseWriter, r *http.Request, _ Session) {
		next.ServeHTTP(w, r)
	})
}

func main() {
	connectDB()
	defer db.Close()
	go cleanupSessions()

	coreH := core.NewHandler(&core.Deps{
		DB: db,
		Tpl: func(w http.ResponseWriter, name string, data any) error {
			return tpl.ExecuteTemplate(w, name, data)
		},
		StartSession: func(w http.ResponseWriter, id int, name, role string) core.SessionInfo {
			created := startSession(w, Session{
				UserID: id,
				Name:   name,
				Role:   role,
			})
			return toCoreSession(created)
		},
		EndSession:    endSession,
		HashPassword:  hashPassword,
		CheckPassword: checkPassword,
		MySQLErrNo:    mysqlErrNo,
	})

	itinH := itinerary.NewHandler(&itinerary.Deps{
		DB: db,
		Tpl: func(w http.ResponseWriter, name string, data any) error {
			return tpl.ExecuteTemplate(w, name, data)
		},
	})

	packingH := packing.NewHandler(db, func(w http.ResponseWriter, name string, data any) error {
		return tpl.ExecuteTemplate(w, name, data)
	})

	mux := http.NewServeMux()

	mux.HandleFunc("/login", coreH.LoginHandler)
	mux.HandleFunc("/logout", coreH.LogoutHandler)
	mux.HandleFunc("POST /api/login", coreH.APILoginHandler)
	mux.HandleFunc("/register", coreH.RegisterHandler)

	mux.HandleFunc("GET /{$}", requireLogin(wrapProtected(coreH.DashboardHandler)))
	mux.HandleFunc("POST /trips", requireLogin(wrapProtected(coreH.CreateTripHandler)))
	mux.HandleFunc("POST /trips/update", requireLogin(wrapProtected(coreH.UpdateTripHandler)))
	mux.HandleFunc("POST /trips/delete", requireLogin(wrapProtected(coreH.DeleteTripHandler)))

	mux.HandleFunc("GET /trips/{tripID}/packing", requireLogin(wrapPacking(packingH.ServePacking)))
	mux.HandleFunc("POST /trips/{tripID}/packing/create", requireLogin(wrapPacking(packingH.CreateItem)))
	mux.HandleFunc("POST /trips/{tripID}/packing/{itemID}/update", requireLogin(wrapPacking(packingH.UpdateItem)))
	mux.HandleFunc("POST /trips/{tripID}/packing/{itemID}/toggle", requireLogin(wrapPacking(packingH.TogglePacked)))
	mux.HandleFunc("POST /trips/{tripID}/packing/{itemID}/delete", requireLogin(wrapPacking(packingH.DeleteItem)))

	mux.HandleFunc("GET /api/trips/{tripID}/packing", apiRequireLogin(wrapPacking(packingH.APIList)))
	mux.HandleFunc("GET /api/trips/{tripID}/holidays", apiRequireLogin(wrapPacking(packingH.APIHolidays)))
	mux.HandleFunc("POST /api/trips/{tripID}/packing", apiRequireLogin(wrapPacking(packingH.APICreate)))
	mux.HandleFunc("PUT /api/trips/{tripID}/packing/{itemID}", apiRequireLogin(wrapPacking(packingH.APIUpdate)))
	mux.HandleFunc("PATCH /api/trips/{tripID}/packing/{itemID}/checklist", apiRequireLogin(wrapPacking(packingH.APITogglePacked)))
	mux.HandleFunc("DELETE /api/trips/{tripID}/packing/{itemID}", apiRequireLogin(wrapPacking(packingH.APIDelete)))

	mux.HandleFunc("GET /itineraries", requireLogin(wrapProtected(itinH.PageHandler)))
	mux.HandleFunc("GET /api/weather", apiRequireLogin(wrapProtected(itinH.APIWeatherHandler)))
	mux.HandleFunc("GET /api/itineraries", apiRequireLogin(wrapProtected(itinH.APIListHandler)))
	mux.HandleFunc("POST /api/itineraries", apiRequireLogin(wrapProtected(itinH.APICreateHandler)))
	mux.HandleFunc("PUT /api/itineraries/{id}", apiRequireLogin(wrapProtected(itinH.APIUpdateHandler)))
	mux.HandleFunc("DELETE /api/itineraries/{id}", apiRequireLogin(wrapProtected(itinH.APIDeleteHandler)))

	// ---- Finance: pengeluaran & anggaran total trip ----
	// /api/trips/{tripID}/expenses   (GET, POST)  dan  .../expenses/{expenseID} (PUT, DELETE)
	// /api/trips/{tripID}/budget     (GET, PUT)
	// /api/exchange-rate?from=USD&to=IDR (GET)
	finSvc := finance.NewService(finance.NewSQLRepository(db))
	finSvc.Rates = finance.NewExchangeClient() // API kurs (Frankfurter) untuk konversi mata uang
	finH := finance.NewHandler(finSvc, financeUserID)
	finH.Register(mux, financeAuth)
	finH.Render = func(w http.ResponseWriter, name string, data any) error {
		return tpl.ExecuteTemplate(w, name, data)
	}
	mux.HandleFunc("GET /trips/{tripID}/expenses", requireLogin(func(w http.ResponseWriter, r *http.Request, s Session) {
		finH.Page(w, r, finance.PageUser{UserID: s.UserID, Name: s.Name, Role: s.Role, CSRF: s.CSRF})
	}))

	srv := &http.Server{
		Addr:              ":8080",
		Handler:           securityHeaders(limitBody(mux)),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	log.Println("Server running at http://localhost:8080")
	log.Fatal(srv.ListenAndServe())
}
