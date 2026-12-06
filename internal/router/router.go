package router

import (
	"encoding/json"
	"net/http"

	"github.com/glenerpizzolato/back-prices/internal/clients/sefaz"
	"github.com/glenerpizzolato/back-prices/internal/config"
	"github.com/glenerpizzolato/back-prices/internal/handlers"
)

func NewRouter(cfg *config.Config, sefazClient *sefaz.Client, items handlers.WatchItemStore, checker handlers.Checker, enqueuer handlers.CheckEnqueuer) http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
	})

	mux.HandleFunc("POST /v1/prices", handlers.SearchPrices(cfg, sefazClient))

	mux.HandleFunc("GET /v1/watch-items", handlers.ListWatchItems(items))
	mux.HandleFunc("POST /v1/watch-items", handlers.CreateWatchItem(items))
	mux.HandleFunc("POST /v1/watch-items/check", handlers.CheckWatchItems(cfg, checker))
	// The cron route only enqueues the task and answers 202; Cloud Tasks calls
	// /v1/watch-items/check back, which runs the check inside a request.
	mux.HandleFunc("POST /v1/watch-items/check/cron", handlers.CronWatchItems(enqueuer))
	mux.HandleFunc("PUT /v1/watch-items/{id}", handlers.UpdateWatchItem(items))
	mux.HandleFunc("DELETE /v1/watch-items/{id}", handlers.DeleteWatchItem(items))

	return ConcurrencyLimitMiddleware(100)(mux)
}
