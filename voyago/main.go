package main

import (
	"fmt"
	"html/template"
	"log"
	"net/http"
	"strings"
	"time"

	"voyago/internal/core"
	"voyago/internal/itinerary"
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

	mux := http.NewServeMux()

	mux.HandleFunc("/login", coreH.LoginHandler)
	mux.HandleFunc("/logout", coreH.LogoutHandler)
	mux.HandleFunc("POST /api/login", coreH.APILoginHandler)
	mux.HandleFunc("/register", coreH.RegisterHandler)

	mux.HandleFunc("GET /{$}", requireLogin(wrapProtected(coreH.DashboardHandler)))
	mux.HandleFunc("POST /trips", requireLogin(wrapProtected(coreH.CreateTripHandler)))
	mux.HandleFunc("POST /trips/update", requireLogin(wrapProtected(coreH.UpdateTripHandler)))
	mux.HandleFunc("POST /trips/delete", requireLogin(wrapProtected(coreH.DeleteTripHandler)))

	mux.HandleFunc("GET /itineraries", requireLogin(wrapProtected(itinH.PageHandler)))
	mux.HandleFunc("GET /api/weather", apiRequireLogin(wrapProtected(itinH.APIWeatherHandler)))
	mux.HandleFunc("GET /api/itineraries", apiRequireLogin(wrapProtected(itinH.APIListHandler)))
	mux.HandleFunc("POST /api/itineraries", apiRequireLogin(wrapProtected(itinH.APICreateHandler)))
	mux.HandleFunc("PUT /api/itineraries/{id}", apiRequireLogin(wrapProtected(itinH.APIUpdateHandler)))
	mux.HandleFunc("DELETE /api/itineraries/{id}", apiRequireLogin(wrapProtected(itinH.APIDeleteHandler)))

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