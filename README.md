# back-prices

Backend do comparador de preços de supermercado de Santiago - RS, sobre os dados do programa **Menor Preço** da Nota Fiscal Gaúcha (SEFAZ-RS).

O serviço tem duas partes:

1. **Busca sob demanda** (`POST /v1/prices`): recebe uma lista de itens e devolve o payload bruto da SEFAZ por item. É um proxy stateless, sem banco.
2. **Lista monitorada** (`/v1/watch-items`): os itens vigiados ficam no Postgres com o preço-alvo e as observações do que o produto precisa ser. A rota de check consulta a SEFAZ, usa um LLM para descartar as ofertas que não batem com as observações e, quando o menor preço válido fica **abaixo do alvo**, manda um resumo para o Discord.

## Como funciona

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
POST /v1/watch-items/check        (a rota que o scheduler chama, sem header de auth)
```

A rota usa sempre o `SEFAZ_TOKEN` do ambiente; não aceita `Authorization` do cliente.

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

O cron **não** roda dentro deste serviço: um job externo chama `POST /v1/watch-items/check`. O run é limitado por `CHECK_TIMEOUT_SECONDS` (padrão 240). Quando **todos** os itens falham (token expirado, SEFAZ fora), a rota responde `502` com o resumo em `data`, para o scheduler marcar a execução como falha; falha parcial continua `200`.

Quando a SEFAZ responde `401` a qualquer item do check, além da falha do item o serviço manda um alerta de erro (`🚨`) no canal de `DISCORD_WEBHOOK_ALERTS`, avisando que o `SEFAZ_TOKEN` expirou ou foi revogado. Não há cooldown: cada 401 gera um alerta, então uma execução com vários itens pode mandar vários. Esse alerta é só do caminho da lista monitorada; 401 com token de usuário no `POST /v1/prices` não notifica.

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
| `POST` | `/v1/watch-items/check` | Roda a lista ativa e devolve o resumo da execução. |

## Rodando localmente

```bash
docker compose up -d postgres   # Postgres 15 em localhost:5432
cp .env.example .env            # preencha SEFAZ_TOKEN, DEEPSEEK_API_KEY e, se for testar alerta, DISCORD_WEBHOOK e DISCORD_WEBHOOK_ALERTS
go run ./cmd/api                # http://localhost:8080
```

As migrações rodam no start (idempotentes): a tabela `watch_items` é criada se não existir e a coluna `emoji` é adicionada se faltar.

Com hot reload ([air](https://github.com/air-verse/air)):

```bash
air                    # usa o .air.toml: recompila e reinicia ao salvar um .go
```

Se o `air` não estiver instalado: `go install github.com/air-verse/air@latest` (o binário fica em `$(go env GOPATH)/bin`).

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
| `CORS_ALLOWED_ORIGINS` | vazio (qualquer origem) | Origens permitidas, separadas por vírgula |
| `SEFAZ_BASE_URL` | `https://mprs.sefaz.rs.gov.br` | Base da API do Menor Preço |
| `SEFAZ_TOKEN` | — | Token do Gov.br: fallback do `POST /v1/prices` quando a requisição não traz `Authorization` e **token único** do check, que não aceita header |
| `SEFAZ_TIMEOUT_SECONDS` | `20` | Timeout de cada chamada à SEFAZ |
| `DATABASE_URL` | `postgres://postgres:postgres@localhost:5432/postgres?sslmode=disable` | Conexão do Postgres |
| `DISCORD_WEBHOOK` | — | Webhook do canal do ambiente; vazio desliga os alertas de preço |
| `DISCORD_WEBHOOK_ALERTS` | — | Webhook do canal de alertas operacionais, usado no aviso de 401 da SEFAZ (token expirado); vazio desliga esse aviso |
| `DEEPSEEK_API_KEY` | — | Chave do DeepSeek; vazia desliga o filtro por LLM (todas as ofertas entram) |
| `DEEPSEEK_BASE_URL` | `https://api.deepseek.com` | Base da API do DeepSeek |
| `DEEPSEEK_MODEL` | `deepseek-chat` | Modelo usado no filtro |
| `DEEPSEEK_TIMEOUT_SECONDS` | `30` | Timeout de cada chamada ao DeepSeek |
| `CHECK_TIMEOUT_SECONDS` | `240` | Tempo máximo de um run de `POST /v1/watch-items/check` |

A janela de busca (`latitude`, `longitude`, `radius_km`, `days`) e os limites de itens e concorrência **não** são variáveis de ambiente: a janela é dinâmica, por requisição (padrão de Santiago - RS em `internal/clients/sefaz/offers.go`), e os limites são constantes no código.

Nunca versione o `.env` nem tokens: o `.env` é gitignored.

## Deploy (GCP Cloud Run)

O deploy segue o padrão dos outros serviços pessoais: GitHub Actions (WIF, sem chave JSON) → imagem no Artifact Registry → `terraform apply` → Cloud Run **privado**. Os arquivos ficam em `.github/workflows/` (`build.yml` e `deploy.yml`) e em `infra/terraform/`.

### Pipeline

| Workflow | Quando roda | O que faz |
| --- | --- | --- |
| `build` | push/PR na `main` | `go mod download`, build, `go test ./...` e `go vet ./...` |
| `deploy gcp` | manual (`workflow_dispatch`) | build e push da imagem com a tag do commit, e `terraform apply` no Cloud Run |

### Provisionamento (uma vez no projeto GCP)

Use `SERVICE_NAME=back-prices`, `SA_NAME=gh-b-prices-sa`, `REPO_NAME=glenerpizzolato/back-prices` e `PROVIDER=gh-provider-b-prices`. As variáveis do projeto (`GCP_PROJECT_ID`, `GCP_PROJECT_NUMBER`, `GCP_REGION`) já vêm do `~/dotfiles/.env`.

```bash
export SERVICE_NAME=back-prices
export SA_NAME=gh-b-prices-sa
export REPO_NAME=glenerpizzolato/back-prices
export PROVIDER=gh-provider-b-prices

gcloud services enable cloudresourcemanager.googleapis.com iam.googleapis.com \
  iamcredentials.googleapis.com run.googleapis.com artifactregistry.googleapis.com \
  --project="$GCP_PROJECT_ID"

gcloud iam service-accounts create "$SA_NAME" --project="$GCP_PROJECT_ID"

gcloud artifacts repositories create "$SERVICE_NAME" \
  --repository-format=docker --project="$GCP_PROJECT_ID" \
  --location="$GCP_REGION" --description="Docker repository for $SERVICE_NAME"

gcloud storage buckets create gs://$GCP_PROJECT_ID-tf-state \
  --project="$GCP_PROJECT_ID" --location="$GCP_REGION" \
  --uniform-bucket-level-access || true

for role in roles/run.admin roles/artifactregistry.writer roles/iam.serviceAccountAdmin \
  roles/resourcemanager.projectIamAdmin roles/storage.admin roles/iam.serviceAccountUser; do
  gcloud projects add-iam-policy-binding "$GCP_PROJECT_ID" \
    --member="serviceAccount:$SA_NAME@$GCP_PROJECT_ID.iam.gserviceaccount.com" --role="$role"
done

gcloud iam workload-identity-pools create "gh-pool" \
  --project="$GCP_PROJECT_ID" --location="global" \
  --display-name="GitHub Actions Pool" || true

gcloud iam workload-identity-pools providers create-oidc "$PROVIDER" \
  --project="$GCP_PROJECT_ID" --location="global" --workload-identity-pool="gh-pool" \
  --display-name="GitHub Actions Provider" \
  --attribute-mapping="google.subject=assertion.sub,attribute.actor=assertion.actor,attribute.repository=assertion.repository" \
  --attribute-condition="assertion.repository == '$REPO_NAME'" \
  --issuer-uri="https://token.actions.githubusercontent.com"

MEMBER="principalSet://iam.googleapis.com/projects/$GCP_PROJECT_NUMBER/locations/global/workloadIdentityPools/gh-pool/attribute.repository/$REPO_NAME"
for role in roles/iam.workloadIdentityUser roles/iam.serviceAccountTokenCreator; do
  gcloud iam service-accounts add-iam-policy-binding "$SA_NAME@$GCP_PROJECT_ID.iam.gserviceaccount.com" \
    --project="$GCP_PROJECT_ID" --role="$role" --member="$MEMBER"
done
```

O Artifact Registry e o bucket de state também são garantidos pelo workflow, então o `create` acima só acelera o primeiro deploy. A SA do app (`back-prices-app-sa`) é criada pelo Terraform.

### Secrets do GitHub (environment `prd`)

| Secret | Valor |
| --- | --- |
| `GCP_PROJECT_ID` | `glener-462118` |
| `GCP_WIF_SA` | `gh-b-prices-sa@glener-462118.iam.gserviceaccount.com` |
| `GCP_WIF_PROVIDER` | saída de `gcloud iam workload-identity-pools providers describe gh-provider-b-prices --project=$GCP_PROJECT_ID --location=global --workload-identity-pool=gh-pool --format="value(name)"` |
| `LIB_CORE_DEPLOY_KEY` | deploy key (SSH) com leitura no `lib-core`, para o `go mod download` no runner e no Docker |
| `DATABASE_URL` | connection string do Postgres de produção (as migrações rodam no boot) |
| `SEFAZ_TOKEN` | JWT do Gov.br usado pelo check (ver validade abaixo) |
| `DEEPSEEK_API_KEY` | chave do DeepSeek (vazia desliga o filtro) |
| `DISCORD_WEBHOOK` | webhook do canal de alertas de preço |
| `DISCORD_WEBHOOK_ALERTS` | webhook do canal de alertas operacionais (401 da SEFAZ) |

### Disparar

Aba **Actions** → workflow **deploy gcp** → **Run workflow**. O deploy é privado: sem `allUsers`. Para dar acesso a um cliente (scheduler ou Kong), rode o `terraform apply` com `-var="invoker_service_account=<email da SA>"` ou adicione o binding pelo `gcloud`.

### Chamar o serviço privado

```bash
# identity token (JWT que começa com eyJ), nunca access token (ya29...)
gcloud run services proxy back-prices --project="$GCP_PROJECT_ID" --region="$GCP_REGION" --port=9090
curl http://localhost:9090/health
```

Fora do proxy, a chamada precisa do header `X-Serverless-Authorization: Bearer <identity token>` para o IAM do Cloud Run; o `Authorization` fica livre para o JWT do Gov.br da aplicação.

### Token do Gov.br no deploy

O `SEFAZ_TOKEN` expira em ~1 h e hoje é uma env var do Cloud Run. Renovou o token, atualize o secret `SEFAZ_TOKEN` e rode o deploy de novo; para um hotfix, `gcloud run services update back-prices --update-env-vars SEFAZ_TOKEN=<jwt>` (o próximo `terraform apply` volta ao valor do secret). Quando o token vence, o check responde `502` e o alerta de 401 cai no `DISCORD_WEBHOOK_ALERTS`.

O job do Cloud Scheduler que chama `POST /v1/watch-items/check` ainda não está no Terraform; quando existir, crie a SA do scheduler e passe o email em `invoker_service_account`.


## Estrutura

```
cmd/api/main.go                        entrada do servidor
internal/alerts/checker.go             regra do check: filtro, comparação e resumo do alerta
internal/clients/sefaz/client.go       cliente da API do Menor Preço
internal/clients/sefaz/offers.go       parsing do payload em ofertas
internal/clients/deepseek/client.go    filtro de ofertas via LLM
internal/config/config.go              configuração via ambiente/.env
internal/db/                           conexão e migrações do Postgres
internal/handlers/prices.go            POST /v1/prices
internal/handlers/watchitems.go        CRUD de /v1/watch-items e rota de check
internal/router/                       rotas, CORS e limite de concorrência
internal/store/watchitems.go           persistência dos itens monitorados
docs/bruno/                            coleção Bruno (abra a pasta docs/bruno)
infra/terraform/                       Cloud Run privado, SA do app e IAM (terraform apply)
.github/workflows/                     build.yml (build/test/vet) e deploy.yml (manual)
docker-compose.yml                     Postgres local
.air.toml                              hot reload do air
```

## Bruno

A coleção executável das rotas fica em [`docs/bruno`](docs/bruno). Abra a pasta no Bruno, selecione o ambiente (`local` ou `prd`) e preencha a variável secreta `gov_token` com o JWT do Gov.br (ela é um `secret` do Bruno, com o valor guardado no app, fora do repositório).

A pasta `watch-items` tem o CRUD e o check (ajuste `watch_item_id` no ambiente para o update e o delete). A pasta `prices` tem a busca sob demanda, e a pasta `sefaz` tem a chamada **direta** ao endpoint do Menor Preço, sem passar pelo backend, útil para inspecionar o payload bruto e validar o token.

Para o ambiente `prd` as variáveis vêm do processo: copie `docs/bruno/.env.example` para `docs/bruno/.env` (gitignored) e preencha `BASE_URL_PRD`; o token continua sendo o `secret` `gov_token`.

## Token do Gov.br (sem celular)

O app oficial do Menor Preço é um web app (Angular/Capacitor) e usa um cliente **público** do Gov.br com PKCE: o `code` é trocado no próprio backend da SEFAZ (`/API/ConsultaMenorPrecoBrasil/api/v1/Login/token`), então não é preciso `client_secret` na sua mão. O comando abaixo abre o login no navegador do desktop, captura o `code` em `http://localhost:8100/spikes/redirect` e troca pelo token:

```bash
go run ./cmd/govtoken -out /tmp/gov_token.txt
```

O token vale ~1 h. Guarde o `refresh_token` impresso (se vier) e renove com `go run ./cmd/govtoken -refresh "<refresh_token>"`.

## Testes

```bash
go test ./...
```
