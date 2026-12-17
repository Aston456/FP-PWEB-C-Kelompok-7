package finance

import (
	"net/http"
	"strconv"
	"sync"
	"time"
)

// limiter: fixed window per user, in-memory.
// Jika server dijalankan lebih dari satu instance, pindahkan ke Redis.
type limiter struct {
	mu      sync.Mutex
	max     int
	window  time.Duration
	buckets map[int64]*bucket
}

type bucket struct {
	count   int
	resetAt time.Time
}

func newLimiter(max int, window time.Duration) *limiter {
	return &limiter{max: max, window: window, buckets: map[int64]*bucket{}}
}

func (l *limiter) allow(userID int64, now time.Time) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()

	// Bersihkan bucket kedaluwarsa agar map tidak membengkak.
	if len(l.buckets) > 5000 {
		for k, b := range l.buckets {
			if now.After(b.resetAt) {
				delete(l.buckets, k)
			}
		}
	}

	b := l.buckets[userID]
	if b == nil || now.After(b.resetAt) {
		b = &bucket{resetAt: now.Add(l.window)}
		l.buckets[userID] = b
	}
	b.count++
	if b.count > l.max {
		return false, b.resetAt.Sub(now)
	}
	return true, 0
}

// limit membatasi jumlah request per user. Dipasang SETELAH pengecekan login,
// jadi hanya request dari user yang sudah terautentikasi yang dihitung.
func (h *Handler) limit(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h.limiter != nil {
			if userID, ok := h.UserID(r); ok {
				if allowed, retry := h.limiter.allow(userID, time.Now()); !allowed {
					w.Header().Set("Retry-After", strconv.Itoa(int(retry.Seconds())+1))
					writeError(w, http.StatusTooManyRequests, "terlalu banyak permintaan, coba lagi nanti")
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}
