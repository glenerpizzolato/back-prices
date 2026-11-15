# back-prices

Backend do comparador de preços de supermercado de Santiago - RS. Recebe uma lista de compras em texto livre e consulta o programa **Menor Preço** da Nota Fiscal Gaúcha (SEFAZ-RS) para cada item.

Esta é a primeira etapa: **uma requisição, uma lista de strings, uma chamada à SEFAZ por item**. Não há normalização de descrição, comparação de preços entre mercados, cache nem banco de dados.

## Como funciona

```
POST /v1/prices
Authorization: Bearer <jwt do Gov.br>

{
  "items": ["arroz 5kg", "leite integral 1l"],
  "search": {
    "latitude": -29.187964,
    "longitude": -54.878119,
    "radius_km": 10,
    "days": 3
  }
}
```

- Cada item vira uma chamada `GET /API/ConsultaMenorPreco/api/v1/Item/PorDescricao` na SEFAZ, executada em paralelo (até 5 por vez, fixo no código).
- O token do usuário é repassado para a SEFAZ e nunca é armazenado. Se a requisição não trouxer `Authorization`, o backend usa `SEFAZ_TOKEN` do ambiente (útil para rodar localmente).
- O `search` é opcional e dinâmico: `latitude`/`longitude` andam juntos, `radius_km` vai de 1 a 100 e `days` de 1 a 30. O que não for enviado cai no padrão de Santiago - RS, 10 km e 3 dias, e a janela efetiva volta na resposta.
- A resposta traz o payload bruto da SEFAZ por item, na mesma ordem da lista.

```json
{
  "status": 200,
  "message": "search completed",
  "data": {
    "search": { "latitude": -29.187964, "longitude": -54.878119, "radius_km": 10, "days": 3 },
    "results": [
      { "term": "arroz 5kg", "success": true, "sefaz_status": 200, "data": [ ... ] },
      { "term": "leite integral 1l", "success": false, "sefaz_status": 401, "error": "Authorization has been denied for this request." }
    ]
  }
}
```

Falha em um item não derruba os outros: a resposta continua `200`, com `success: false` e o motivo em `error`. Erros do pedido em si: `401` sem token, `400` com corpo inválido, lista vazia, mais de 20 itens ou `search` inválido, `429` quando o limite de requisições simultâneas do servidor é atingido.

O shape do payload da SEFAZ ainda não está documentado — por isso `data` é repassado como veio.

## Rodando localmente

```bash
cp .env.example .env   # preencha o SEFAZ_TOKEN se quiser testar sem header
go run ./cmd/api       # http://localhost:8080
```

Com hot reload ([air](https://github.com/air-verse/air)):

```bash
air                    # usa o .air.toml: recompila e reinicia ao salvar um .go
```

Se o `air` não estiver instalado: `go install github.com/air-verse/air@latest` (o binário fica em `$(go env GOPATH)/bin`).

```bash
curl -X POST http://localhost:8080/v1/prices \
  -H 'Content-Type: application/json' \
  -H 'Authorization: Bearer <jwt>' \
  -d '{"items":["arroz 5kg","leite integral 1l"],"search":{"latitude":-29.187964,"longitude":-54.878119,"radius_km":10,"days":3}}'
```

## Configuração

| Variável | Padrão | Descrição |
| --- | --- | --- |
| `PORT` | `8080` | Porta do servidor |
| `ENV` | — | Ambiente (`LOCAL`, `PRD`...) |
| `SERVICE_NAME` | `back-prices` | Nome usado nos logs |
| `CORS_ALLOWED_ORIGINS` | vazio (qualquer origem) | Origens permitidas, separadas por vírgula |
| `SEFAZ_BASE_URL` | `https://mprs.sefaz.rs.gov.br` | Base da API do Menor Preço |
| `SEFAZ_TOKEN` | — | Token de fallback quando a requisição não traz `Authorization` |
| `SEFAZ_TIMEOUT_SECONDS` | `20` | Timeout de cada chamada à SEFAZ |

A janela de busca (`latitude`, `longitude`, `radius_km`, `days`) e os limites de itens e concorrência **não** são variáveis de ambiente: a janela é dinâmica, por requisição, e os limites são constantes no código (`internal/handlers/prices.go`).

Nunca versione o `.env` nem tokens: o `.env` é gitignored.

## Estrutura

```
cmd/api/main.go                    entrada do servidor
internal/clients/sefaz/client.go   cliente da API do Menor Preço
internal/config/config.go          configuração via ambiente/.env
internal/handlers/prices.go        POST /v1/prices
internal/router/                   rotas, CORS e limite de concorrência
docs/bruno/                        coleção Bruno (abra a pasta docs/bruno)
.air.toml                          hot reload do air
```

## Bruno

A coleção executável das rotas fica em [`docs/bruno`](docs/bruno). Abra a pasta no Bruno, selecione o ambiente (`local` ou `prd`) e preencha a variável secreta `gov_token` com o JWT do Gov.br (ela é um `secret` do Bruno, com o valor guardado no app, fora do repositório).

Para o ambiente `prd` as variáveis vêm do processo: copie `docs/bruno/.env.example` para `docs/bruno/.env` (gitignored) e preencha `BASE_URL_PRD`; o token continua sendo o `secret` `gov_token`.

## Testes

```bash
go test ./...
```
