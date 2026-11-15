package router

import (
	"encoding/json"
	"net/http"

	"github.com/glenerpizzolato/back-prices/internal/clients/sefaz"
	"github.com/glenerpizzolato/back-prices/internal/config"
	"github.com/glenerpizzolato/back-prices/internal/handlers"
)

func NewRouter(cfg *config.Config, sefazClient *sefaz.Client) http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
	})

	mux.HandleFunc("POST /v1/prices", handlers.SearchPrices(cfg, sefazClient))

	handler := CORSMiddleware(cfg.CORSAllowedOrigins)(mux)
	handler = ConcurrencyLimitMiddleware(100)(handler)
	return handler
}
