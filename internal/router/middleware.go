package router

import (
	"net/http"
)

// ConcurrencyLimitMiddleware caps how many requests are handled at once and
// answers 429 when the limit is reached, instead of queueing forever.
func ConcurrencyLimitMiddleware(max int) func(http.Handler) http.Handler {
	sem := make(chan struct{}, max)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
				next.ServeHTTP(w, r)
			default:
				http.Error(w, "Too Many Requests", http.StatusTooManyRequests)
			}
		})
	}
}
