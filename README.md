# back-prices

[![build](https://github.com/glenerpizzolato/back-prices/actions/workflows/build.yml/badge.svg)](https://github.com/glenerpizzolato/back-prices/actions/workflows/build.yml)
![Go](https://img.shields.io/badge/Go-1.26-00ADD8?logo=go&logoColor=white)
![Postgres](https://img.shields.io/badge/Postgres-15-4169E1?logo=postgresql&logoColor=white)
![Cloud Run](https://img.shields.io/badge/Cloud%20Run-GCP-4285F4?logo=googlecloud&logoColor=white)
![Discord](https://img.shields.io/badge/alertas-Discord-5865F2?logo=discord&logoColor=white)

Backend do meu monitor de preços de supermercado no **Brasil**. Ele cruza uma lista de produtos com os preços realmente praticados nos mercados da região — os dados vêm das notas fiscais do programa **Menor Preço** (Nota Fiscal Gaúcha, SEFAZ-RS) — e avisa no **Discord** (que cai como notificação no celular) quando algum item entra em oferta de verdade, abaixo do preço que eu defini como aceitável.

A foto é a prova de que funcionou: a oferta que estava na loja é a mesma que o serviço encontrou nas notas fiscais e entregou no alerta, com produto, preço, mercado, endereço e mapa.

| 🏷️ A oferta na loja | 📲 O aviso no celular | 💬 Os detalhes no Discord |
| :---: | :---: | :---: |
| <img src="docs/readme/market_promotion.jpg" width="200" alt="Oferta de coxa e sobrecoxa de frango no mercado"> | <img src="docs/readme/phone_notification.jpg" width="200" alt="Notificação do b-prices na tela do celular"> | <img src="docs/readme/discord_notification.jpg" width="440" alt="Embed de alerta de preço no canal do Discord"> |
| A promoção real, encontrada pela nota fiscal. | O alerta chega no celular pelo Discord. | O embed confirma produto, preço, mercado, endereço e mapa. |

## Por que

Cansado de perder ofertas e de cair em promoção maquiada, resolvi construir meu próprio serviço de monitoramento de preços: ele me avisa automaticamente quando um produto da minha lista entra em oferta real nos mercados da região.

Em vez de varrer encartes, o serviço parte de uma fonte objetiva — as notas fiscais emitidas — e deixa o resto comigo: eu escolho o que monitorar, quanto aceito pagar e até que distância vale a pena ir.

## O que ele faz

- 🧾 **Preços reais via Nota Fiscal**: os dados vêm das notas emitidas pelo programa Menor Preço, então o alerta reflete o preço que foi realmente praticado — não um encarte ou uma placa desatualizada.
- 🎯 **Preço-alvo personalizado**: eu escolho quais produtos monitorar e defino o valor máximo que aceito pagar por cada um.
- 📍 **Filtro por distância**: a busca respeita um raio máximo a partir da minha localização (até 30 km, limite da SEFAZ) e o alerta mostra a distância até a loja — ninguém merece atravessar a cidade por centavos.
- 🤖 **LLM leve na triagem**: um modelo pequeno aplica regras específicas por item (ex.: manter só a Heineken de um tamanho e ignorar o resto).
- 📲 **Alerta onde eu já estou**: o resumo chega no Discord, com produto, preço, mercado, endereço, distância e link do mapa.

## Cobertura

A busca é feita por coordenada, então o serviço não é preso a uma cidade: funciona em todo o Brasil onde o programa Menor Preço tem dados. Teste feito em dez/2026:

- **Atende**: AC, AL, AP, CE, DF, ES, PA, PE, PI, RJ, RN, RS, RO, RR, SC, SE e TO.
- **Ainda não atende**: AM, BA, GO, MA, MG, MS, MT, PB, PR e SP — nesses estados a SEFAZ responde `400` com "este estado não faz parte do projeto Menor Preço RS".

A busca sob demanda recebe a localização por requisição. A lista monitorada usa a janela padrão do código (`sefaz.DefaultParams`), que pode ser ajustada para a sua região em [`internal/clients/sefaz/offers.go`](internal/clients/sefaz/offers.go).

## Como funciona

O serviço tem duas partes que compartilham o mesmo cliente da SEFAZ:

1. **Busca sob demanda** (`POST /v1/prices`): recebe uma lista de itens e devolve o payload bruto da SEFAZ por item. É um proxy stateless, sem banco.
2. **Lista monitorada** (`/v1/watch-items`): os itens vigiados ficam no Postgres com o preço-alvo e as observações do que o produto precisa ser. A rota de check consulta a SEFAZ, usa um LLM para descartar as ofertas que não batem com as observações e, quando o menor preço válido fica **abaixo do alvo**, manda um resumo para o Discord.

### Busca sob demanda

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
- O `search` é opcional e dinâmico: `latitude`/`longitude` andam juntos, `radius_km` vai de 1 a 30 (limite da SEFAZ) e `days` de 1 a 30. O que não for enviado cai no padrão do código (`sefaz.DefaultParams`), e a janela efetiva volta na resposta.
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

Falha em um item não derruba os outros: a resposta continua `200`, com `success: false` e o motivo em `error`. Erros do pedido em si: `401` sem token, `400` com corpo inválido, lista vazia, mais de 20 itens ou `search` inválido, e `429` quando o limite de requisições simultâneas do servidor é atingido.

### Lista monitorada e alertas

Um item monitorado tem quatro campos de negócio:

| Campo | O que é |
| --- | --- |
| `item` | Termo enviado à SEFAZ (em português, porque é comparado com a descrição livre da NF-e). |
| `observations` | O que o produto precisa ser, em texto livre. Vai para o prompt do LLM. |
| `emoji` | Emoji do item (opcional, até 8 caracteres), usado no campo do alerta no Discord. Ex.: `🍗` para frango. |
| `price` | Preço-alvo. O alerta dispara quando o menor preço válido fica **abaixo** dele. |

O `item` é o termo enviado à SEFAZ; as `observations` só filtram o que voltou. A API devolve no máximo as 100 notas mais baratas do termo, então um produto mais caro pode nem aparecer: `item: "frango"` traz empanado, steak, ração e cortes baratos, mas normalmente nenhum peito; para monitorar peito, use `item: "peito de frango"`. Se o filtro descartar tudo (`offers_kept: 0` no log), o item não tem oferta válida e não alerta.

```
POST /v1/watch-items/check/cron    (a rota que o scheduler chama: enfileira a task e responde 202)
POST /v1/watch-items/check         (o worker: roda o check de verdade, chamado pela task do Cloud Tasks)
```

A rota usa sempre o `SEFAZ_TOKEN` do ambiente; não aceita `Authorization` do cliente. A janela também é fixa: o check usa o `sefaz.DefaultParams` do código, não a janela enviada no `POST /v1/prices` — para monitorar outra região, ajuste essas coordenadas em [`internal/clients/sefaz/offers.go`](internal/clients/sefaz/offers.go).

Para cada item ativo:

1. Busca as ofertas na SEFAZ pelo termo `item`.
2. Manda as ofertas + `observations` para o **DeepSeek**, que responde quais ofertas realmente batem com as observações. Ex.: `frango` com `peito de frango, 1 kg, sem osso e sem pele` descarta pacotes de 700 g, cortes com osso e empanados. **Sem `observations`, o filtro é pulado** e todas as ofertas entram na comparação. Se o LLM falhar, o item é pulado: uma oferta não filtrada poderia alertar no produto errado.
3. Compara a oferta válida mais barata com o `price` do item.
4. Se estiver abaixo do alvo **e** o item ainda não tiver alertado nessa queda, entra no resumo e recebe `last_alerted_at`.

No fim, **um único embed** resume a execução (um campo por item abaixo do alvo, mais a contagem de falhas). Cada campo traz o emoji e o nome do item, a descrição do produto encontrado, o preço, o mercado, o endereço, a distância e um link do Google Maps com as coordenadas:

```
🍗 frango
Peito De Frango Kg
R$ 15,98 (alvo R$ 25,00)
📍 Adair Carlos Bazana • AV PADRE ASSIS, 60, GASPAR DUTRA, Santiago/RS • 2,8 km
🗺️ [-29.177915, -54.851890](https://www.google.com/maps?q=-29.177915,-54.851890)
```

Sem nada abaixo do alvo, o canal fica em silêncio. Quando o preço volta para o alvo ou acima, `last_alerted_at` é limpo — a próxima queda alerta de novo. O resumo respeita os limites do Discord (25 campos e ~6000 caracteres por embed); se não couber, os últimos itens viram um campo `Outros`.

```json
{
  "status": 200,
  "message": "check completed",
  "data": {
    "checked": 2,
    "alerts": [
      {
        "item": "arroz",
        "emoji": "🍚",
        "description": "ARROZ SAO PEDRO T1 1KG",
        "target_price": 5.5,
        "found_price": 3.79,
        "market": "1033 -PGL DISTRIBUICAO DE ALIMENTOS LTDA",
        "address": "AV PADRE ASSIS, 60, GASPAR DUTRA, Santiago/RS",
        "distance_km": 2.78,
        "latitude": -29.177915,
        "longitude": -54.85189
      }
    ],
    "failures": [],
    "notified": true
  }
}
```

O cron **não** roda dentro deste serviço: um job externo (Cloud Scheduler) chama `POST /v1/watch-items/check/cron`, que **enfileira uma task no Cloud Tasks e responde `202` na hora**. O Cloud Tasks chama `POST /v1/watch-items/check` de volta, que roda o check **dentro de uma requisição** — é isso que mantém `cpu_idle = true` no Cloud Run: o serviço não precisa de CPU ligada fora de requisição. O `202` existe porque o run é limitado por um timeout fixo no código (240 s, `alerts.CheckTimeout`) e o `attempt_deadline` padrão do Cloud Scheduler HTTP é 180 s.

A fila é `b-prices-default-queue` (1 task concorrente), com 5 tentativas, backoff de 60 s a 600 s e `dispatch_deadline` padrão de 10 min, folgado sobre os 240 s do run. Quando **todos** os itens falham (token expirado, SEFAZ fora), a rota de check responde `502` e o Cloud Tasks tenta de novo; falha parcial continua `200`. A task tem nome fixo (`watch-items-check`): o Cloud Tasks deduplica nomes por cerca de 1 h, então um disparo duplo (retry do scheduler, chamada manual) não abre duas execuções.

Fora de produção, a rota de cron só **loga** o envio — assim um `go run` local não enfileira uma task que rodaria o check de produção.

Quando a SEFAZ responde `401` a qualquer item do check, além da falha do item o serviço manda um alerta de erro (`🚨`) no canal de `DISCORD_WEBHOOK_ALERTS`, avisando que o `SEFAZ_TOKEN` expirou ou foi revogado. Não há cooldown: cada 401 gera um alerta, então uma execução com vários itens pode mandar vários. Esse alerta é só do caminho da lista monitorada; 401 com token de usuário no `POST /v1/prices` não notifica. Como o Cloud Tasks tenta de novo quando o check responde `502`, um token vencido pode gerar até 5 rodadas de alertas antes de a task desistir — é o `max_attempts` da fila.

### Logs do check

O check loga cada etapa em JSON (`slog`), o que permite acompanhar uma execução pelo log do serviço:

- `watch list check started` e `watch list check finished`: quantidade de itens ativos, alertas, falhas, se o resumo foi enviado ao Discord e a duração total do run.
- Por item: `checking watch item` (preço-alvo e observações), `offers fetched` (quantidade de ofertas e a mais barata **antes** do filtro), `offers filtered` (quantas sobraram e o tempo do filtro) e `watch item checked` (oferta válida mais barata, se ficou abaixo do alvo, se já tinha alertado e se alertou agora).
- No filtro: `calling DeepSeek to filter offers`, `DeepSeek answered` (a resposta bruta do modelo, como `{"keep":[1]}`, e os índices mantidos) e `DeepSeek filter finished` (quantas ofertas ficaram e a duração). Falha do modelo loga `DeepSeek filter failed` e o item entra em `failures`.

O token do Gov.br nunca aparece nos logs. Os itens rodam com concorrência 3, então os eventos de itens diferentes se intercalam; o campo `item` identifica cada um.

### Payload da SEFAZ

O `PorDescricao` devolve as 100 notas mais baratas da janela, em dois formatos:

- `itens`: uma entrada por nota fiscal.
- `itensComAgrupamento`: uma entrada por produto e estabelecimento, com `qtdAgrupados` contando as notas. É a lista usada pelo check, porque é menor e não perde nada.

Cada entrada tem `texDesc` (descrição), `vlrItem` (valor), `vlrDescItem` (desconto, informativo), `nomeUnidCom` (unidade), `dthEmiNFe` (emissão da nota) e `estabelecimento` (`nomeFant`, `nomeContrib`, `kmDistancia`, endereço). O topo traz ainda `menorPreco`, `maiorPreco`, `menorDistancia`, `maiorDistancia`, `qtdItens` e `fonte`.

## Rotas

| Método | Rota | O que faz |
| --- | --- | --- |
| `GET` | `/health` | Health check. |
| `POST` | `/v1/prices` | Busca sob demanda de uma lista de itens (payload bruto). |
| `GET` | `/v1/watch-items` | Lista os itens monitorados e o estado do último check. |
| `POST` | `/v1/watch-items` | Cria um item monitorado (`item` e `price` obrigatórios). |
| `PUT` | `/v1/watch-items/{id}` | Atualiza um item; campo omitido mantém o valor atual. |
| `DELETE` | `/v1/watch-items/{id}` | Remove um item. |
| `POST` | `/v1/watch-items/check` | Roda a lista ativa e devolve o resumo da execução (chamada pela task do Cloud Tasks). |
| `POST` | `/v1/watch-items/check/cron` | Enfileira o check no Cloud Tasks e responde `202` (chamada pelo scheduler). |

## Rodando localmente

Pré-requisitos:

- Go 1.26+.
- Docker (para o Postgres do `docker-compose.yml`).
- Acesso ao módulo privado `github.com/glenerpizzolato/lib-core` (usado nos alertas). Sem ele, o `go mod download` falha — configure sua chave SSH no GitHub.
- Opcional: [air](https://github.com/air-verse/air) para hot reload.

```bash
docker compose up -d postgres   # Postgres 15 em localhost:5432
cp .env.example .env            # preencha SEFAZ_TOKEN, DEEPSEEK_API_KEY e, se for testar alerta, DISCORD_WEBHOOK e DISCORD_WEBHOOK_ALERTS
go run ./cmd/api                # http://localhost:8080
```

As migrações rodam no start (idempotentes): a tabela `watch_items` é criada se não existir e a coluna `emoji` é adicionada se faltar.

Com hot reload:

```bash
air                    # usa o .air.toml: recompila e reinicia ao salvar um .go
```

Se o `air` não estiver instalado: `go install github.com/air-verse/air@latest` (o binário fica em `$(go env GOPATH)/bin`).

Exemplo de uso:

```bash
curl -X POST http://localhost:8080/v1/watch-items \
  -H 'Content-Type: application/json' \
  -d '{"item":"frango","observations":"peito de frango, 1 kg, sem osso e sem pele","emoji":"🍗","price":25}'

curl -X POST http://localhost:8080/v1/watch-items/check
```

## Configuração

| Variável | Padrão | Descrição |
| --- | --- | --- |
| `PORT` | `8080` | Porta do servidor |
| `ENV` | — | Ambiente (`LOCAL`, `PRD`...) |
| `SERVICE_NAME` | `back-prices` | Nome usado nos logs e no embed do Discord |
| `SEFAZ_BASE_URL` | `https://mprs.sefaz.rs.gov.br` | Base da API do Menor Preço |
| `SEFAZ_TOKEN` | — | Token do Gov.br: fallback do `POST /v1/prices` quando a requisição não traz `Authorization` e **token único** do check, que não aceita header |
| `DATABASE_URL` | `postgres://postgres:postgres@localhost:5432/postgres?sslmode=disable` | Conexão do Postgres |
| `DISCORD_WEBHOOK` | — | Webhook do canal do ambiente; vazio desliga os alertas de preço |
| `DISCORD_WEBHOOK_ALERTS` | — | Webhook do canal de alertas operacionais, usado no aviso de 401 da SEFAZ (token expirado); vazio desliga esse aviso |
| `DEEPSEEK_API_KEY` | — | Chave do DeepSeek; vazia desliga o filtro por LLM (todas as ofertas entram) |
| `DEEPSEEK_BASE_URL` | `https://api.deepseek.com` | Base da API do DeepSeek |
| `GCP_PROJECT_ID` | — | Projeto do Cloud Tasks usado pela rota de cron; sem ele (e fora de produção) a rota só loga o envio |
| `GCP_LOCATION` | `us-central1` | Região da fila do Cloud Tasks |
| `SERVICE_URL` | — | URL do serviço, alvo e audience do token OIDC da task; o Terraform preenche com a URL determinística |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | — | Endpoint OTLP/HTTP do Grafana Cloud (card OpenTelemetry da stack); vazio desliga traces, métricas e logs |
| `OTEL_EXPORTER_OTLP_HEADERS` | — | Header do gateway OTLP (`Authorization=Basic <base64(Instance ID:token)>`); é segredo |
| `SERVICE_VERSION` | — | Versão do serviço nos traces/métricas; o Terraform preenche com a tag da imagem |

A janela de busca (`latitude`, `longitude`, `radius_km`, `days`), os limites de itens e concorrência, os timeouts e o modelo do DeepSeek **não** são variáveis de ambiente: a janela é dinâmica, por requisição (o padrão de desenvolvimento fica em `internal/clients/sefaz/offers.go`), e os limites, timeouts e o modelo são constantes no código (`sefaz.DefaultTimeout`, `deepseek.DefaultTimeout`, `deepseek.DefaultModel` e `alerts.CheckTimeout`).

Nunca versione o `.env` nem tokens: o `.env` é gitignored.

## Deploy (GCP Cloud Run)

O provisionamento único no GCP (APIs, SAs, Artifact Registry, bucket de state, WIF), os secrets do GitHub, o Cloud Run **privado**, como autorizar um cliente e validar estão em [`docs/deploy.md`](docs/deploy.md).

- `build.yml`: push/PR na `main` → `go test ./...` e `go vet ./...`.
- `deploy.yml`: manual (`workflow_dispatch`) → WIF, imagem no Artifact Registry e `terraform apply` que provisiona o Cloud Run.

O `SEFAZ_TOKEN` expira em ~1 h e hoje é env var do Cloud Run: atualize o secret e redeploy (detalhes em [`docs/deploy.md`](docs/deploy.md#12-token-do-govbr-expira-em-1-h)). Quando vence, o check responde `502` e o alerta de 401 cai no `DISCORD_WEBHOOK_ALERTS`.

## Observabilidade (Grafana Cloud)

A telemetria é **opcional** e vem desligada: sem `OTEL_EXPORTER_OTLP_ENDPOINT` o serviço loga só no stdout (Cloud Logging), e nenhum dado sai. Configurado, ele envia **traces** (cada requisição HTTP pelo `otelhttp`), **métricas** (runtime Go: heap, GC, goroutines, e duração/contagem das requisições) e **logs** (tudo que passa pelo `slog`, espelhado do stdout) para o **Grafana Cloud Free** via OTLP/HTTP.

Local: preencha as duas variáveis no `.env`. Produção: crie os secrets `OTEL_EXPORTER_OTLP_ENDPOINT` e `OTEL_EXPORTER_OTLP_HEADERS` no environment `prd` do GitHub; o `deploy.yml` os passa ao Terraform, que injeta no Cloud Run. O passo a passo (stack, Instance ID, access policy token, dashboard e problemas comuns) está em [`docs/observability.md`](docs/observability.md), e `./scripts/check-telemetry.sh` valida endpoint e credencial mandando um span de teste.

## Estrutura

```
cmd/api/main.go                        entrada do servidor
cmd/govtoken/main.go                   login no Gov.br pelo navegador e troca do code pelo token
internal/alerts/checker.go             regra do check: filtro, comparação e resumo do alerta
internal/clients/sefaz/client.go       cliente da API do Menor Preço
internal/clients/sefaz/offers.go       parsing do payload em ofertas
internal/clients/deepseek/client.go    filtro de ofertas via LLM
internal/config/config.go              configuração via ambiente/.env
internal/db/                           conexão e migrações do Postgres
internal/handlers/prices.go            POST /v1/prices
internal/handlers/watchitems.go        CRUD de /v1/watch-items, rota de check e rota de cron
internal/tasks/tasks.go                enfileira o check no Cloud Tasks (ou log-only fora de produção)
internal/router/                       rotas e limite de concorrência
internal/store/watchitems.go           persistência dos itens monitorados
internal/telemetry/telemetry.go        traces, métricas e logs por OTLP (opt-in)
docs/bruno/                            coleção Bruno (abra a pasta docs/bruno)
docs/deploy.md                         provisionamento GCP, secrets e deploy
docs/observability.md                  Grafana Cloud: stack, token e como conferir
docs/readme/                           capturas usadas neste README
scripts/check-telemetry.sh             diagnóstico do endpoint/credencial OTLP
infra/terraform/                       Cloud Run privado, SA do app, fila do Cloud Tasks e IAM
.github/workflows/                     build.yml (build/test/vet) e deploy.yml (manual)
docker-compose.yml                     Postgres local
.air.toml                              hot reload do air
```

## Bruno

A coleção executável das rotas fica em [`docs/bruno`](docs/bruno). Abra a pasta no Bruno, selecione o ambiente (`local` ou `prd`) e preencha a variável secreta `gcp_token` com um identity token do Cloud Run (`gcloud auth print-identity-token`, começa com `eyJ`). Ela vai no header de coleção `X-Serverless-Authorization` e é um `secret` do Bruno, com o valor guardado no app, fora do repositório. No `local` ela fica vazia.

A pasta `watch-items` tem o CRUD, o `check` e o `cron` (o update e o delete usam o path param `:watch_item_id`, com o valor de exemplo na própria requisição), e a pasta `prices` tem a busca sob demanda. Nenhuma rota do serviço usa JWT de usuário: o `POST /v1/prices` usa o `SEFAZ_TOKEN` do servidor, e o check também; o token do Gov.br é configurado direto na aplicação (`SEFAZ_TOKEN`). O `cron` **não** roda o check: ele enfileira a task no Cloud Tasks e responde `202`, então no ambiente local ele só loga o envio.

A pasta `sefaz` chama a API do Menor Preço (SEFAZ-RS) **direto**, sem passar pelo back-prices, para inspecionar o payload bruto e depurar um termo: `search by description` é o `GET /API/ConsultaMenorPreco/api/v1/Item/PorDescricao`. Ela usa `sefaz_base_url` (fixa em `https://mprs.sefaz.rs.gov.br`) e o secret `SEFAZ_TOKEN` (o mesmo access token da aplicação, ~1 h, gerado com `go run ./cmd/govtoken`), nos dois ambientes. O header de coleção `X-Serverless-Authorization` é sobrescrito vazio nessa pasta, para o identity token do GCP nunca ir para a SEFAZ.

Para o ambiente `prd` as variáveis vêm do processo: copie `docs/bruno/.env.example` para `docs/bruno/.env` (gitignored) e preencha `BASE_URL_PRD`; os secrets são `gcp_token` e `SEFAZ_TOKEN`.

## Token do Gov.br (sem celular)

O app oficial do Menor Preço é um web app (Angular/Capacitor) e usa um cliente **público** do Gov.br com PKCE: o `code` é trocado no próprio backend da SEFAZ (`/API/ConsultaMenorPrecoBrasil/api/v1/Login/token`), então não é preciso `client_secret` na sua mão. O comando abaixo abre o login no navegador do desktop, captura o `code` em `http://localhost:8100/spikes/redirect` e troca pelo token:

```bash
go run ./cmd/govtoken -out /tmp/gov_token.txt
```

O token vale ~1 h. Guarde o `refresh_token` impresso (se vier) e renove com `go run ./cmd/govtoken -refresh "<refresh_token>"`.

## Testes

```bash
go test ./...
go vet ./...
```
