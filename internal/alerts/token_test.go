package alerts

import (
	"testing"

	"github.com/glenerpizzolato/lib-core/notify"
)

func TestTokenAlerterSendsTheAlert(t *testing.T) {
	notifier := &fakeNotifier{enabled: true}

	NewTokenAlerter(notifier).TokenRejected(
		"/API/ConsultaMenorPreco/api/v1/Item/PorDescricao",
		"Authorization has been denied for this request.",
	)

	if len(notifier.sent) != 1 {
		t.Fatalf("notifications = %d, want 1", len(notifier.sent))
	}

	sent := notifier.sent[0]
	if sent.Level != notify.LevelError {
		t.Errorf("level = %q, want %q", sent.Level, notify.LevelError)
	}
	if sent.Title != "Token da SEFAZ rejeitado (401)" {
		t.Errorf("title = %q", sent.Title)
	}
	if len(sent.Fields) != 2 {
		t.Fatalf("fields = %+v", sent.Fields)
	}
	if sent.Fields[0].Name != "Endpoint" || sent.Fields[0].Value != "/API/ConsultaMenorPreco/api/v1/Item/PorDescricao" {
		t.Errorf("endpoint field = %+v", sent.Fields[0])
	}
	if sent.Fields[1].Name != "Resposta da SEFAZ" || sent.Fields[1].Value != "Authorization has been denied for this request." {
		t.Errorf("message field = %+v", sent.Fields[1])
	}
}

func TestTokenAlerterFallsBackToADefaultMessage(t *testing.T) {
	notifier := &fakeNotifier{enabled: true}

	NewTokenAlerter(notifier).TokenRejected("/path", "")

	if len(notifier.sent) != 1 {
		t.Fatalf("notifications = %d, want 1", len(notifier.sent))
	}
	if got := notifier.sent[0].Fields[1].Value; got == "" {
		t.Error("the message field must never be empty")
	}
}

func TestTokenAlerterIsInertWithoutWebhook(t *testing.T) {
	notifier := &fakeNotifier{enabled: false}
	NewTokenAlerter(notifier).TokenRejected("/path", "denied")

	if len(notifier.sent) != 0 {
		t.Errorf("notifications = %d, want 0", len(notifier.sent))
	}
}

func TestTokenAlerterToleratesNil(t *testing.T) {
	var alerter *TokenAlerter
	alerter.TokenRejected("/path", "denied")
}
