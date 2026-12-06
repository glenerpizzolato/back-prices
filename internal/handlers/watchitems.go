package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/glenerpizzolato/back-prices/internal/alerts"
	"github.com/glenerpizzolato/back-prices/internal/clients/sefaz"
	"github.com/glenerpizzolato/back-prices/internal/config"
	"github.com/glenerpizzolato/back-prices/internal/store"
	"github.com/glenerpizzolato/back-prices/internal/tasks"
)

const (
	maxWatchItemLength    = 120
	maxObservationsLength = 2000
	maxEmojiLength        = 8
	maxPrice              = 1_000_000
)

// WatchItemStore is the slice of the store the CRUD handlers need.
type WatchItemStore interface {
	List(ctx context.Context) ([]store.WatchItem, error)
	Get(ctx context.Context, id int64) (*store.WatchItem, error)
	Create(ctx context.Context, item store.WatchItem) (*store.WatchItem, error)
	Update(ctx context.Context, id int64, item store.WatchItem) (*store.WatchItem, error)
	Delete(ctx context.Context, id int64) error
}

// Checker runs the watch list against the price source.
type Checker interface {
	Check(ctx context.Context, token string) (alerts.Report, error)
}

// watchItemRequest is the body of the create and update calls. Every field is
// a pointer so an omitted field can keep the current value on update.
type watchItemRequest struct {
	Item         *string  `json:"item"`
	Observations *string  `json:"observations"`
	Emoji        *string  `json:"emoji"`
	Price        *float64 `json:"price"`
	Active       *bool    `json:"active"`
}

// ListWatchItems returns every watched item, active or not.
func ListWatchItems(items WatchItemStore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		list, err := items.List(r.Context())
		if err != nil {
			JSONError(w, http.StatusInternalServerError, "failed to list watch items")
			return
		}
		JSONResponse(w, http.StatusOK, "watch items", list)
	}
}

// CreateWatchItem adds one item to the watch list.
func CreateWatchItem(items WatchItemStore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		payload, ok := decodeWatchItem(w, r)
		if !ok {
			return
		}
		if payload.Item == nil || payload.Price == nil {
			JSONError(w, http.StatusBadRequest, `"item" and "price" are required`)
			return
		}

		item, err := buildWatchItem(payload, store.WatchItem{Active: true})
		if err != nil {
			JSONError(w, http.StatusBadRequest, err.Error())
			return
		}

		created, err := items.Create(r.Context(), item)
		if err != nil {
			writeStoreError(w, err)
			return
		}
		JSONResponse(w, http.StatusCreated, "watch item created", created)
	}
}

// UpdateWatchItem replaces the editable fields of one item. Omitted fields keep
// the current value.
func UpdateWatchItem(items WatchItemStore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := parseID(w, r)
		if !ok {
			return
		}

		payload, ok := decodeWatchItem(w, r)
		if !ok {
			return
		}

		current, err := items.Get(r.Context(), id)
		if err != nil {
			writeStoreError(w, err)
			return
		}

		item, err := buildWatchItem(payload, *current)
		if err != nil {
			JSONError(w, http.StatusBadRequest, err.Error())
			return
		}

		updated, err := items.Update(r.Context(), id, item)
		if err != nil {
			writeStoreError(w, err)
			return
		}
		JSONResponse(w, http.StatusOK, "watch item updated", updated)
	}
}

// DeleteWatchItem removes one item from the watch list.
func DeleteWatchItem(items WatchItemStore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := parseID(w, r)
		if !ok {
			return
		}

		if err := items.Delete(r.Context(), id); err != nil {
			writeStoreError(w, err)
			return
		}
		JSONResponse(w, http.StatusOK, "watch item deleted", nil)
	}
}

// CheckWatchItems runs every active item and answers with the summary of the
// run. It is the route the scheduler calls. The SEFAZ token is always the
// server one (SEFAZ_TOKEN): the route takes no client credential.
func CheckWatchItems(cfg *config.Config, checker Checker) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token := sefaz.NormalizeToken(cfg.SefazToken)
		if token == "" {
			slog.Default().Warn("watch items check skipped: SEFAZ_TOKEN is not set")
			JSONError(w, http.StatusInternalServerError, "SEFAZ_TOKEN is not set: the check runs with the server token")
			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), alerts.CheckTimeout)
		defer cancel()

		report, err := checker.Check(ctx, token)
		if err != nil {
			JSONError(w, http.StatusInternalServerError, "failed to run the check: "+err.Error())
			return
		}
		// A run where every item failed is an operational failure (expired
		// token, SEFAZ down), not a "nothing on sale" answer: answer 502 so the
		// scheduler marks the run as failed.
		if report.Checked > 0 && len(report.Failures) == report.Checked {
			JSONResponse(w, http.StatusBadGateway, "every item failed in the check", report)
			return
		}
		JSONResponse(w, http.StatusOK, "check completed", report)
	}
}

// CheckEnqueuer hands the check to the worker. Cloud Tasks calls
// CheckWatchItems as a new request, so the run gets CPU for its whole length
// even with cpu_idle=true.
type CheckEnqueuer interface {
	EnqueueCheck(ctx context.Context) error
}

// enqueueTimeout bounds the enqueue call. The cron route exists to answer fast:
// the scheduler must not wait for the 240s run, so a slow enqueue fails the
// trigger instead of holding the request.
const enqueueTimeout = 10 * time.Second

// CronWatchItems enqueues the check and answers 202 right away. The run happens
// in the background, when Cloud Tasks calls CheckWatchItems, so the client
// (scheduler or manual call) never waits for the full check.
func CronWatchItems(enqueuer CheckEnqueuer) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), enqueueTimeout)
		defer cancel()

		err := enqueuer.EnqueueCheck(ctx)
		switch {
		case errors.Is(err, tasks.ErrAlreadyScheduled):
			// Cloud Tasks deduplicated the task name: a run is already queued.
			JSONResponse(w, http.StatusAccepted, "check already scheduled", nil)
		case err != nil:
			slog.Default().Error("failed to enqueue the watch items check", "error", err)
			JSONError(w, http.StatusBadGateway, "failed to schedule the check")
		default:
			JSONResponse(w, http.StatusAccepted, "check scheduled", nil)
		}
	}
}

// buildWatchItem merges the payload over the base item and validates the
// result. It is used for create (empty base) and update (current item).
func buildWatchItem(payload watchItemRequest, base store.WatchItem) (store.WatchItem, error) {
	item := base

	if payload.Item != nil {
		item.Item = strings.TrimSpace(*payload.Item)
	}
	if item.Item == "" {
		return store.WatchItem{}, errors.New(`"item" is required`)
	}
	if len(item.Item) > maxWatchItemLength {
		return store.WatchItem{}, errors.New(`"item" must have at most ` + strconv.Itoa(maxWatchItemLength) + " characters")
	}

	if payload.Observations != nil {
		item.Observations = strings.TrimSpace(*payload.Observations)
	}
	if len(item.Observations) > maxObservationsLength {
		return store.WatchItem{}, errors.New(`"observations" must have at most ` + strconv.Itoa(maxObservationsLength) + " characters")
	}

	if payload.Emoji != nil {
		item.Emoji = strings.TrimSpace(*payload.Emoji)
	}
	if utf8.RuneCountInString(item.Emoji) > maxEmojiLength {
		return store.WatchItem{}, errors.New(`"emoji" must have at most ` + strconv.Itoa(maxEmojiLength) + " characters")
	}

	if payload.Price != nil {
		item.Price = math.Round(*payload.Price*100) / 100
	}
	if item.Price <= 0 || item.Price > maxPrice {
		return store.WatchItem{}, errors.New(`"price" must be greater than 0 and at most ` + strconv.Itoa(maxPrice))
	}

	if payload.Active != nil {
		item.Active = *payload.Active
	}

	return item, nil
}

func decodeWatchItem(w http.ResponseWriter, r *http.Request) (watchItemRequest, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)

	var payload watchItemRequest
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		JSONError(w, http.StatusBadRequest, `invalid body: send {"item": "frango", "observations": "1 kg, sem dorsal", "price": 29.9}`)
		return watchItemRequest{}, false
	}
	return payload, true
}

func parseID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		JSONError(w, http.StatusBadRequest, "invalid id")
		return 0, false
	}
	return id, true
}

func writeStoreError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		JSONError(w, http.StatusNotFound, "watch item not found")
	case errors.Is(err, store.ErrDuplicate):
		JSONError(w, http.StatusConflict, "watch item already exists")
	default:
		JSONError(w, http.StatusInternalServerError, "failed to persist the watch item")
	}
}
