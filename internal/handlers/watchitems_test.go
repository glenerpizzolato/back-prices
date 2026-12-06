package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/glenerpizzolato/back-prices/internal/alerts"
	"github.com/glenerpizzolato/back-prices/internal/config"
	"github.com/glenerpizzolato/back-prices/internal/store"
	"github.com/glenerpizzolato/back-prices/internal/tasks"
)

type fakeWatchStore struct {
	mu     sync.Mutex
	items  map[int64]store.WatchItem
	nextID int64
	err    error
}

func newFakeWatchStore(items ...store.WatchItem) *fakeWatchStore {
	fake := &fakeWatchStore{items: make(map[int64]store.WatchItem), nextID: 1}
	for _, item := range items {
		fake.items[item.ID] = item
		if item.ID >= fake.nextID {
			fake.nextID = item.ID + 1
		}
	}
	return fake
}

func (f *fakeWatchStore) List(context.Context) ([]store.WatchItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}

	list := make([]store.WatchItem, 0, len(f.items))
	for _, item := range f.items {
		list = append(list, item)
	}
	return list, nil
}

func (f *fakeWatchStore) Get(_ context.Context, id int64) (*store.WatchItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}

	item, ok := f.items[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	return &item, nil
}

func (f *fakeWatchStore) Create(_ context.Context, item store.WatchItem) (*store.WatchItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	for _, existing := range f.items {
		if existing.Item == item.Item {
			return nil, store.ErrDuplicate
		}
	}

	item.ID = f.nextID
	f.nextID++
	f.items[item.ID] = item
	return &item, nil
}

func (f *fakeWatchStore) Update(_ context.Context, id int64, item store.WatchItem) (*store.WatchItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	if _, ok := f.items[id]; !ok {
		return nil, store.ErrNotFound
	}

	item.ID = id
	f.items[id] = item
	return &item, nil
}

func (f *fakeWatchStore) Delete(_ context.Context, id int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	if _, ok := f.items[id]; !ok {
		return store.ErrNotFound
	}
	delete(f.items, id)
	return nil
}

type fakeChecker struct {
	report alerts.Report
	err    error

	mu     sync.Mutex
	tokens []string
}

func (f *fakeChecker) Check(_ context.Context, token string) (alerts.Report, error) {
	f.mu.Lock()
	f.tokens = append(f.tokens, token)
	f.mu.Unlock()

	if f.err != nil {
		return alerts.Report{}, f.err
	}
	return f.report, nil
}

func callWatchHandler(t *testing.T, handler http.HandlerFunc, method, target, body string, pathValues map[string]string) (int, APIResponse) {
	t.Helper()

	request := httptest.NewRequest(method, target, strings.NewReader(body))
	for key, value := range pathValues {
		request.SetPathValue(key, value)
	}

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	var envelope APIResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode response: %v (body: %s)", err, recorder.Body.String())
	}
	return recorder.Code, envelope
}

func watchItemData(t *testing.T, envelope APIResponse) store.WatchItem {
	t.Helper()

	raw, err := json.Marshal(envelope.Data)
	if err != nil {
		t.Fatalf("encode data: %v", err)
	}

	var item store.WatchItem
	if err := json.Unmarshal(raw, &item); err != nil {
		t.Fatalf("decode data: %v", err)
	}
	return item
}

func TestCreateWatchItem(t *testing.T) {
	fake := newFakeWatchStore()

	status, envelope := callWatchHandler(t, CreateWatchItem(fake), http.MethodPost, "/v1/watch-items",
		`{"item":"  frango ","observations":" 1 kg, sem dorsal ","emoji":" 🍗 ","price":10.555}`, nil)

	if status != http.StatusCreated {
		t.Fatalf("status = %d, want %d (message: %s)", status, http.StatusCreated, envelope.Message)
	}

	item := watchItemData(t, envelope)
	if item.Item != "frango" || item.Observations != "1 kg, sem dorsal" || item.Emoji != "🍗" || item.Price != 10.56 {
		t.Errorf("item = %+v", item)
	}
	if !item.Active {
		t.Error("a new item should be active by default")
	}
}

func TestCreateWatchItemRejectsInvalidPayload(t *testing.T) {
	tests := map[string]string{
		"malformed":      `{"item":`,
		"missing item":   `{"price":10}`,
		"blank item":     `{"item":"   ","price":10}`,
		"missing price":  `{"item":"frango"}`,
		"zero price":     `{"item":"frango","price":0}`,
		"negative price": `{"item":"frango","price":-1}`,
		"too long item":  `{"item":"` + strings.Repeat("a", maxWatchItemLength+1) + `","price":10}`,
		"too long notes": `{"item":"frango","observations":"` + strings.Repeat("a", maxObservationsLength+1) + `","price":10}`,
		"too long emoji": `{"item":"frango","emoji":"` + strings.Repeat("🍗", maxEmojiLength+1) + `","price":10}`,
	}

	for name, body := range tests {
		t.Run(name, func(t *testing.T) {
			fake := newFakeWatchStore()
			status, _ := callWatchHandler(t, CreateWatchItem(fake), http.MethodPost, "/v1/watch-items", body, nil)
			if status != http.StatusBadRequest {
				t.Fatalf("status = %d, want %d", status, http.StatusBadRequest)
			}
			if len(fake.items) != 0 {
				t.Error("nothing should be persisted")
			}
		})
	}
}

func TestCreateWatchItemRejectsDuplicate(t *testing.T) {
	fake := newFakeWatchStore(store.WatchItem{ID: 1, Item: "frango", Price: 10, Active: true})

	status, _ := callWatchHandler(t, CreateWatchItem(fake), http.MethodPost, "/v1/watch-items",
		`{"item":"frango","price":10}`, nil)
	if status != http.StatusConflict {
		t.Fatalf("status = %d, want %d", status, http.StatusConflict)
	}
}

func TestUpdateWatchItemKeepsOmittedFields(t *testing.T) {
	fake := newFakeWatchStore(store.WatchItem{
		ID: 7, Item: "frango", Observations: "1 kg, sem dorsal", Emoji: "🍗", Price: 10, Active: true,
	})

	status, envelope := callWatchHandler(t, UpdateWatchItem(fake), http.MethodPut, "/v1/watch-items/7",
		`{"price":8}`, map[string]string{"id": "7"})
	if status != http.StatusOK {
		t.Fatalf("status = %d, want %d (message: %s)", status, http.StatusOK, envelope.Message)
	}

	item := watchItemData(t, envelope)
	if item.Item != "frango" || item.Observations != "1 kg, sem dorsal" || item.Emoji != "🍗" || item.Price != 8 || !item.Active {
		t.Errorf("item = %+v", item)
	}
}

func TestUpdateWatchItemCanClearEmoji(t *testing.T) {
	fake := newFakeWatchStore(store.WatchItem{ID: 7, Item: "frango", Emoji: "🍗", Price: 10, Active: true})

	_, envelope := callWatchHandler(t, UpdateWatchItem(fake), http.MethodPut, "/v1/watch-items/7",
		`{"emoji":""}`, map[string]string{"id": "7"})

	if emoji := watchItemData(t, envelope).Emoji; emoji != "" {
		t.Errorf("emoji = %q, want empty", emoji)
	}
}

func TestUpdateWatchItemCanDeactivate(t *testing.T) {
	fake := newFakeWatchStore(store.WatchItem{ID: 7, Item: "frango", Price: 10, Active: true})

	_, envelope := callWatchHandler(t, UpdateWatchItem(fake), http.MethodPut, "/v1/watch-items/7",
		`{"active":false}`, map[string]string{"id": "7"})

	if watchItemData(t, envelope).Active {
		t.Error("active = true, want false")
	}
}

func TestUpdateWatchItemNotFound(t *testing.T) {
	status, _ := callWatchHandler(t, UpdateWatchItem(newFakeWatchStore()), http.MethodPut, "/v1/watch-items/99",
		`{"price":8}`, map[string]string{"id": "99"})
	if status != http.StatusNotFound {
		t.Fatalf("status = %d, want %d", status, http.StatusNotFound)
	}
}

func TestUpdateWatchItemRejectsInvalidID(t *testing.T) {
	status, _ := callWatchHandler(t, UpdateWatchItem(newFakeWatchStore()), http.MethodPut, "/v1/watch-items/abc",
		`{"price":8}`, map[string]string{"id": "abc"})
	if status != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d", status, http.StatusBadRequest)
	}
}

func TestDeleteWatchItem(t *testing.T) {
	fake := newFakeWatchStore(store.WatchItem{ID: 3, Item: "arroz", Price: 10, Active: true})
	handler := DeleteWatchItem(fake)

	status, _ := callWatchHandler(t, handler, http.MethodDelete, "/v1/watch-items/3", "", map[string]string{"id": "3"})
	if status != http.StatusOK {
		t.Fatalf("status = %d, want %d", status, http.StatusOK)
	}

	status, _ = callWatchHandler(t, handler, http.MethodDelete, "/v1/watch-items/3", "", map[string]string{"id": "3"})
	if status != http.StatusNotFound {
		t.Fatalf("second delete status = %d, want %d", status, http.StatusNotFound)
	}
}

func TestListWatchItems(t *testing.T) {
	fake := newFakeWatchStore(
		store.WatchItem{ID: 1, Item: "arroz", Price: 10, Active: true},
		store.WatchItem{ID: 2, Item: "frango", Price: 20, Active: false},
	)

	status, envelope := callWatchHandler(t, ListWatchItems(fake), http.MethodGet, "/v1/watch-items", "", nil)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want %d", status, http.StatusOK)
	}

	raw, err := json.Marshal(envelope.Data)
	if err != nil {
		t.Fatalf("encode data: %v", err)
	}
	var items []store.WatchItem
	if err := json.Unmarshal(raw, &items); err != nil {
		t.Fatalf("decode data: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("items = %d, want 2", len(items))
	}
}

func TestListWatchItemsReturnsStoreError(t *testing.T) {
	fake := newFakeWatchStore()
	fake.err = errors.New("database down")

	status, _ := callWatchHandler(t, ListWatchItems(fake), http.MethodGet, "/v1/watch-items", "", nil)
	if status != http.StatusInternalServerError {
		t.Fatalf("status = %d, want %d", status, http.StatusInternalServerError)
	}
}

func TestCheckWatchItemsRequiresTheConfiguredToken(t *testing.T) {
	checker := &fakeChecker{}

	status, _ := callWatchHandler(t, CheckWatchItems(&config.Config{}, checker), http.MethodPost, "/v1/watch-items/check", "", nil)
	if status != http.StatusInternalServerError {
		t.Fatalf("status = %d, want %d", status, http.StatusInternalServerError)
	}
	if len(checker.tokens) != 0 {
		t.Error("the checker must not run without SEFAZ_TOKEN")
	}
}

func TestCheckWatchItemsUsesTheConfiguredTokenAndIgnoresTheHeader(t *testing.T) {
	checker := &fakeChecker{report: alerts.Report{Checked: 2, Alerts: []alerts.Alert{}, Failures: []alerts.Failure{}}}
	request := httptest.NewRequest(http.MethodPost, "/v1/watch-items/check", nil)
	request.Header.Set("Authorization", "Bearer header-token")

	recorder := httptest.NewRecorder()
	CheckWatchItems(&config.Config{SefazToken: "env-token"}, checker).ServeHTTP(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusOK)
	}
	if len(checker.tokens) != 1 || checker.tokens[0] != "env-token" {
		t.Fatalf("tokens = %+v, want the SEFAZ_TOKEN value", checker.tokens)
	}
}

func TestCheckWatchItemsFallsBackToConfiguredToken(t *testing.T) {
	checker := &fakeChecker{report: alerts.Report{Alerts: []alerts.Alert{}, Failures: []alerts.Failure{}}}

	status, _ := callWatchHandler(t, CheckWatchItems(&config.Config{SefazToken: "env-token"}, checker),
		http.MethodPost, "/v1/watch-items/check", "", nil)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want %d", status, http.StatusOK)
	}
	if len(checker.tokens) != 1 || checker.tokens[0] != "env-token" {
		t.Fatalf("tokens = %+v", checker.tokens)
	}
}

func TestCheckWatchItemsReturnsTheReport(t *testing.T) {
	checker := &fakeChecker{report: alerts.Report{
		Checked: 1,
		Alerts: []alerts.Alert{{
			Item: "frango", TargetPrice: 10, FoundPrice: 8.5, Market: "Mercado A",
		}},
		Failures: []alerts.Failure{},
		Notified: true,
	}}

	status, envelope := callWatchHandler(t, CheckWatchItems(&config.Config{SefazToken: "env-token"}, checker),
		http.MethodPost, "/v1/watch-items/check", "", nil)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want %d", status, http.StatusOK)
	}

	raw, err := json.Marshal(envelope.Data)
	if err != nil {
		t.Fatalf("encode data: %v", err)
	}
	var report alerts.Report
	if err := json.Unmarshal(raw, &report); err != nil {
		t.Fatalf("decode data: %v", err)
	}
	if report.Checked != 1 || len(report.Alerts) != 1 || report.Alerts[0].FoundPrice != 8.5 || !report.Notified {
		t.Errorf("report = %+v", report)
	}
}

func TestCheckWatchItemsReturnsCheckerError(t *testing.T) {
	checker := &fakeChecker{err: errors.New("database down")}

	status, _ := callWatchHandler(t, CheckWatchItems(&config.Config{SefazToken: "env-token"}, checker),
		http.MethodPost, "/v1/watch-items/check", "", nil)
	if status != http.StatusInternalServerError {
		t.Fatalf("status = %d, want %d", status, http.StatusInternalServerError)
	}
}

func TestCheckWatchItemsFailsWhenEveryItemFails(t *testing.T) {
	checker := &fakeChecker{report: alerts.Report{
		Checked:  2,
		Alerts:   []alerts.Alert{},
		Failures: []alerts.Failure{{Item: "arroz", Error: "SEFAZ returned 401"}, {Item: "frango", Error: "SEFAZ returned 401"}},
	}}

	status, envelope := callWatchHandler(t, CheckWatchItems(&config.Config{SefazToken: "env-token"}, checker),
		http.MethodPost, "/v1/watch-items/check", "", nil)
	if status != http.StatusBadGateway {
		t.Fatalf("status = %d, want %d", status, http.StatusBadGateway)
	}
	if envelope.Data == nil {
		t.Error("the report should still come back in data")
	}
}

func TestCheckWatchItemsKeeps200WhenOnlySomeItemsFail(t *testing.T) {
	checker := &fakeChecker{report: alerts.Report{
		Checked:  2,
		Alerts:   []alerts.Alert{},
		Failures: []alerts.Failure{{Item: "arroz", Error: "SEFAZ returned 401"}},
	}}

	status, _ := callWatchHandler(t, CheckWatchItems(&config.Config{SefazToken: "env-token"}, checker),
		http.MethodPost, "/v1/watch-items/check", "", nil)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want %d", status, http.StatusOK)
	}
}

func TestCheckWatchItemsKeeps200WhenTheListIsEmpty(t *testing.T) {
	checker := &fakeChecker{report: alerts.Report{Checked: 0, Alerts: []alerts.Alert{}, Failures: []alerts.Failure{}}}

	status, _ := callWatchHandler(t, CheckWatchItems(&config.Config{SefazToken: "env-token"}, checker),
		http.MethodPost, "/v1/watch-items/check", "", nil)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want %d", status, http.StatusOK)
	}
}

type fakeEnqueuer struct {
	mu    sync.Mutex
	calls int
	err   error
}

func (f *fakeEnqueuer) EnqueueCheck(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.calls++
	return f.err
}

func TestCronWatchItemsEnqueuesAndAnswers202(t *testing.T) {
	enqueuer := &fakeEnqueuer{}

	status, _ := callWatchHandler(t, CronWatchItems(enqueuer),
		http.MethodPost, "/v1/watch-items/check/cron", "", nil)
	if status != http.StatusAccepted {
		t.Fatalf("status = %d, want %d", status, http.StatusAccepted)
	}
	if enqueuer.calls != 1 {
		t.Fatalf("enqueue calls = %d, want 1", enqueuer.calls)
	}
}

func TestCronWatchItemsKeeps202WhenTheCheckIsAlreadyScheduled(t *testing.T) {
	enqueuer := &fakeEnqueuer{err: fmt.Errorf("wrap: %w", tasks.ErrAlreadyScheduled)}

	status, envelope := callWatchHandler(t, CronWatchItems(enqueuer),
		http.MethodPost, "/v1/watch-items/check/cron", "", nil)
	if status != http.StatusAccepted {
		t.Fatalf("status = %d, want %d", status, http.StatusAccepted)
	}
	if envelope.Message != "check already scheduled" {
		t.Errorf("message = %q, want %q", envelope.Message, "check already scheduled")
	}
}

func TestCronWatchItemsAnswers502WhenTheEnqueueFails(t *testing.T) {
	enqueuer := &fakeEnqueuer{err: errors.New("cloud tasks unavailable")}

	status, _ := callWatchHandler(t, CronWatchItems(enqueuer),
		http.MethodPost, "/v1/watch-items/check/cron", "", nil)
	if status != http.StatusBadGateway {
		t.Fatalf("status = %d, want %d", status, http.StatusBadGateway)
	}
}
