package alerts

import "github.com/glenerpizzolato/lib-core/notify"

// TokenAlerter warns on Discord when the price source rejects the service
// token. It uses its own notifier (DISCORD_WEBHOOK_ALERTS) so a token problem
// does not get lost among the price alerts of the main channel.
type TokenAlerter struct {
	notifier Notifier
}

func NewTokenAlerter(notifier Notifier) *TokenAlerter {
	return &TokenAlerter{notifier: notifier}
}

// TokenRejected sends one alert per rejected call. There is no cooldown: the
// operator asked to see every 401 the check hits.
func (a *TokenAlerter) TokenRejected(endpoint, message string) {
	if a == nil || !a.notifier.Enabled() {
		return
	}

	if message == "" {
		message = "sem mensagem no corpo da resposta"
	}

	a.notifier.SendAsync(notify.Notification{
		Title:       "Token da SEFAZ rejeitado (401)",
		Description: "A API do Menor Preço recusou o token do servidor. O SEFAZ_TOKEN expirou ou foi revogado: atualize o token no ambiente para a lista monitorada voltar a rodar.",
		Level:       notify.LevelError,
		Fields: []notify.Field{
			{Name: "Endpoint", Value: endpoint},
			{Name: "Resposta da SEFAZ", Value: message},
		},
	})
}
