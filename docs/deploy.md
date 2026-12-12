# Deploy (GitHub Actions + Terraform + GCP Cloud Run)

Guia de provisionamento único do `back-prices` no GCP e do deploy pelo GitHub Actions. O fluxo usa **Workload Identity Federation (WIF)** para o GitHub autenticar no GCP sem chave JSON de longa duração, **Terraform com state no GCS** para provisionar o Cloud Run e **deploy manual** por `workflow_dispatch`.

```
código → build da imagem → Artifact Registry → Terraform apply → Cloud Run (privado)
                                                                     ↑        ↑
                                                     Cloud Tasks (cron)┘      └ scheduler/Kong (quando existir)
```

O Cloud Run sobe **privado**: sem `allUsers`, e o Terraform só cria o binding de `roles/run.invoker` se `invoker_service_account` for passado. O job do Cloud Scheduler ainda não está no Terraform, mas o **caminho do cron** está: `infra/terraform/tasks.tf` cria a fila do Cloud Tasks, a SA da task e os bindings de IAM.

## 0. Variáveis do provisionamento

As variáveis do projeto pessoal já vêm setadas pelo `~/dotfiles/.env` em todo shell (`GCP_PROJECT_ID`, `GCP_PROJECT_NUMBER`, `GCP_REGION`, `GCP_LOCATION`). Só as específicas do serviço precisam ser exportadas:

```bash
export SERVICE_NAME=back-prices
export SA_NAME=gh-b-prices-sa
export APP_SA_NAME=back-prices-app-sa
export REPO_NAME=glenerpizzolato/back-prices
export PROVIDER=gh-provider-b-prices
```

A SA do GitHub e o provider abreviam só o prefixo de tipo (`back-` → `b-`), enquanto a SA do app e o repositório do Artifact Registry mantêm o nome completo — o nome do serviço não tem `-service`, então a SA do app é `back-prices-app-sa`.

## 1. Habilitar as APIs

```bash
gcloud services enable \
  cloudresourcemanager.googleapis.com \
  iam.googleapis.com \
  iamcredentials.googleapis.com \
  run.googleapis.com \
  artifactregistry.googleapis.com \
  --project="$GCP_PROJECT_ID"
```

## 2. Criar a Service Account do GitHub

Esta SA roda o Terraform no CI e precisa criar Cloud Run, SAs e bindings.

```bash
gcloud iam service-accounts create "$SA_NAME" \
  --project="$GCP_PROJECT_ID" \
  --display-name="GitHub Actions deploy for back-prices"
```

## 3. Service Account do app

O Terraform cria a `back-prices-app-sa` (`google_service_account.app_sa`) no primeiro apply; ela é a identidade das revisões do Cloud Run.

> Não crie a SA à mão antes do primeiro apply: o Terraform falharia com `409 already exists`. Para adotar uma SA criada manualmente, importe para o state:

```bash
cd infra/terraform
terraform init -backend-config="bucket=$GCP_PROJECT_ID-tf-state"
terraform import \
  -var="gcp_project_id=$GCP_PROJECT_ID" \
  -var="image_url=placeholder" \
  -var="database_url=placeholder" \
  google_service_account.app_sa \
  "projects/$GCP_PROJECT_ID/serviceAccounts/$APP_SA_NAME@$GCP_PROJECT_ID.iam.gserviceaccount.com"
```

## 4. Criar o repositório no Artifact Registry

```bash
gcloud artifacts repositories create "$SERVICE_NAME" \
  --repository-format=docker \
  --project="$GCP_PROJECT_ID" \
  --location="$GCP_REGION" \
  --description="Docker repository for back-prices"
```

O `deploy.yml` também garante o repositório antes do push (`gcloud artifacts repositories describe ... || create`), como já faz com o bucket de state. Sem ele, o push falha com `error from registry: Repository "back-prices" not found`.

A imagem publicada fica em:

```
$GCP_REGION-docker.pkg.dev/$GCP_PROJECT_ID/back-prices/back-prices:<sha>
```

## 5. Criar o bucket de state do Terraform

O bucket é **compartilhado** entre os serviços do projeto; cada um usa um prefixo no backend (`terraform/state/back-prices`). Se já existir, pule.

```bash
gcloud storage buckets create "gs://$GCP_PROJECT_ID-tf-state" \
  --project="$GCP_PROJECT_ID" \
  --location="$GCP_REGION" \
  --uniform-bucket-level-access
```

## 6. Conceder permissões à SA do GitHub

```bash
for role in \
  roles/run.admin \
  roles/cloudtasks.queueAdmin \
  roles/artifactregistry.writer \
  roles/iam.serviceAccountAdmin \
  roles/resourcemanager.projectIamAdmin \
  roles/storage.admin \
  roles/iam.serviceAccountUser; do
  gcloud projects add-iam-policy-binding "$GCP_PROJECT_ID" \
    --member="serviceAccount:$SA_NAME@$GCP_PROJECT_ID.iam.gserviceaccount.com" \
    --role="$role"
done
```

`roles/cloudtasks.queueAdmin` é o que permite ao Terraform criar a fila do cron e os bindings de IAM dela (seção 11.1). A SA do app recebe, pelo Terraform, só `roles/cloudtasks.enqueuer` na fila e `roles/iam.serviceAccountUser` na SA da task.

## 7. Criar o pool e o provider de Workload Identity

O pool `gh-pool` é compartilhado entre todos os repositórios. O provider é **por repositório**; se o pool já existir, crie só o provider.

```bash
gcloud iam workload-identity-pools create "gh-pool" \
  --project="$GCP_PROJECT_ID" \
  --location="global" \
  --display-name="GitHub Actions Pool"
```

```bash
gcloud iam workload-identity-pools providers create-oidc "$PROVIDER" \
  --project="$GCP_PROJECT_ID" \
  --location="global" \
  --workload-identity-pool="gh-pool" \
  --display-name="back-prices" \
  --attribute-mapping="google.subject=assertion.sub,attribute.actor=assertion.actor,attribute.repository=assertion.repository" \
  --attribute-condition="assertion.repository == '$REPO_NAME'" \
  --issuer-uri="https://token.actions.githubusercontent.com"
```

## 8. Conectar o repositório à SA (WIF)

```bash
MEMBER="principalSet://iam.googleapis.com/projects/$GCP_PROJECT_NUMBER/locations/global/workloadIdentityPools/gh-pool/attribute.repository/$REPO_NAME"

for role in roles/iam.workloadIdentityUser roles/iam.serviceAccountTokenCreator; do
  gcloud iam service-accounts add-iam-policy-binding "$SA_NAME@$GCP_PROJECT_ID.iam.gserviceaccount.com" \
    --project="$GCP_PROJECT_ID" \
    --role="$role" \
    --member="$MEMBER"
done
```

Obtenha o caminho completo do provider para usar no secret do GitHub:

```bash
gcloud iam workload-identity-pools providers describe "$PROVIDER" \
  --project="$GCP_PROJECT_ID" \
  --location="global" \
  --workload-identity-pool="gh-pool" \
  --format="value(name)"
```

## 9. Secrets do GitHub

Em **Settings > Secrets and variables > Actions**, no environment `prd` (o workflow declara `environment: prd`):

| Secret | Valor |
| --- | --- |
| `GCP_PROJECT_ID` | ID do projeto GCP (`glener-462118`) |
| `GCP_WIF_SA` | `gh-b-prices-sa@<PROJECT_ID>.iam.gserviceaccount.com` |
| `GCP_WIF_PROVIDER` | caminho completo retornado pelo comando acima |
| `LIB_CORE_DEPLOY_KEY` | deploy key (SSH) com leitura no `lib-core`, usada no `go mod download` do runner e do Docker |
| `DATABASE_URL` | conexão Postgres de produção (as migrações rodam no boot) |
| `SEFAZ_TOKEN` | JWT do Gov.br usado pelo check (expira em ~1 h; ver seção 12) |
| `DEEPSEEK_API_KEY` | chave do DeepSeek (vazia desliga o filtro por LLM) |
| `DISCORD_WEBHOOK` | webhook do canal de alertas de preço |
| `DISCORD_WEBHOOK_ALERTS` | webhook do canal de alertas operacionais (401 da SEFAZ) |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | endpoint OTLP/HTTP do Grafana Cloud (vazio desliga a telemetria; ver [`observability.md`](observability.md)) |
| `OTEL_EXPORTER_OTLP_HEADERS` | `Authorization=Basic <base64(Instance ID:token)>` do gateway OTLP |

O `deploy.yml` passa `DATABASE_URL`, `SEFAZ_TOKEN`, `DEEPSEEK_API_KEY`, `DISCORD_WEBHOOK`, `DISCORD_WEBHOOK_ALERTS`, `OTEL_EXPORTER_OTLP_ENDPOINT` e `OTEL_EXPORTER_OTLP_HEADERS` ao Terraform como `-var`; o provider e a SA do WIF ficam só na autenticação do workflow.

## 10. Primeiro deploy e validação

1. Rode o workflow **deploy gcp** em **Actions > deploy gcp > Run workflow**.
2. Confira a revisão e a URL:

    ```bash
    gcloud run services describe back-prices \
      --project="$GCP_PROJECT_ID" \
      --region="$GCP_REGION" \
      --format="value(status.url)"
    ```

3. Como o serviço é privado, valide pelo proxy do `gcloud`:

    ```bash
    gcloud run services proxy back-prices \
      --project="$GCP_PROJECT_ID" \
      --region="$GCP_REGION" \
      --port=9090

    curl -s http://localhost:9090/health
    ```

4. Fora do proxy, a chamada precisa de um **identity token** (JWT que começa com `eyJ`), nunca access token (`ya29...`), no header `X-Serverless-Authorization` — o `Authorization` fica livre para o JWT do Gov.br da aplicação:

    ```bash
    curl -s -H "X-Serverless-Authorization: Bearer $(gcloud auth print-identity-token)" \
      https://<service-url>/health
    ```

## 11. Autorizar um cliente a invocar (scheduler, Cloud Tasks ou Kong)

O Terraform cria o `google_cloud_run_v2_service_iam_member` só quando `invoker_service_account` é informado:

```bash
cd infra/terraform
terraform apply -auto-approve \
  -var="gcp_project_id=$GCP_PROJECT_ID" \
  -var="image_url=<imagem atual>" \
  -var="database_url=<database_url>" \
  -var="invoker_service_account=<email da SA>"
```

Alternativa pontual pelo `gcloud` (some no próximo apply se não for para o Terraform):

```bash
gcloud run services add-iam-policy-binding back-prices \
  --project="$GCP_PROJECT_ID" \
  --region="$GCP_REGION" \
  --member="serviceAccount:<email da SA>" \
  --role="roles/run.invoker"
```

## 11.1. Caminho do cron (Cloud Tasks)

`infra/terraform/tasks.tf` provisiona tudo o que o cron precisa, sem depender de `invoker_service_account`:

| Recurso | Nome / valor |
| --- | --- |
| Fila | `b-prices-default-queue` (local `watch_items_queue`), 1 dispatch concorrente |
| Task | nome fixo `watch-items-check`, chamada `POST <service_url>/v1/watch-items/check` |
| SA da task | `back-prices-tasks-sa` (só `roles/run.invoker` no serviço) |
| Retry | 5 tentativas, backoff de 60 s a 600 s |
| Enqueue | `roles/cloudtasks.enqueuer` na fila para a SA do app |

O fluxo: o scheduler chama `POST /v1/watch-items/check/cron`, que enfileira a task e responde `202`; o Cloud Tasks chama `POST /v1/watch-items/check`, dentro de uma requisição — por isso o serviço continua com `cpu_idle = true` (sem CPU ligada fora de requisição, sem custo de instância ociosa).

O nome da fila e o da task são **constantes no código** (`tasks.Queue` e `tasks.CheckTaskName`, em `internal/tasks/tasks.go`) e repetidos no `locals` de `tasks.tf`: não são env var nem `-var`, para os dois não divergirem. Se renomear, mude os dois juntos. A task tem nome fixo de propósito: o Cloud Tasks deduplica o nome por cerca de 1 h, então um disparo duplo não abre duas execuções.

O `SERVICE_URL` (env var do Cloud Run) usa a **URL determinística** do serviço (`https://<service_name>-<project_number>.<region>.run.app`), que o Terraform monta com `data.google_project.current.number`. Ela pode ser calculada antes do serviço existir, então não há ciclo entre a env var e o próprio Cloud Run. A task usa essa URL como alvo e como `audience` do token OIDC; a rota de check ignora o token, ele só existe para o Cloud Run aceitar a chamada.

Permissões: a SA do app precisa de `roles/cloudtasks.enqueuer` na fila e de `roles/iam.serviceAccountUser` na `back-prices-tasks-sa` (para o Cloud Tasks assinar o OIDC com ela); a `back-prices-tasks-sa` precisa só de `roles/run.invoker` no serviço. Tudo no Terraform.

Validar depois do apply:

```bash
gcloud tasks queues describe b-prices-default-queue --location="$GCP_REGION" --project="$GCP_PROJECT_ID"

# dispara o caminho inteiro: 202 na hora, run alguns segundos depois
curl -s -X POST -H "X-Serverless-Authorization: Bearer $(gcloud auth print-identity-token)" \
  -H "Content-Type: application/json" -d '{}' https://<service-url>/v1/watch-items/check/cron
```

O job do Cloud Scheduler em si ainda **não** está no Terraform. Quando criar, aponte para `/v1/watch-items/check/cron` (e não `/check`), com `attempt_deadline` de 60 s — o ack é imediato. Nome do job no cron-job.org: `b-prices-days-of-the-week-09-and-15-watch-items-check-cron`.

## 12. Token do Gov.br (expira em ~1 h)

O `SEFAZ_TOKEN` é curto e hoje vai como **env var** do Cloud Run (secret do GitHub → Terraform). Renovou o token, atualize o secret `SEFAZ_TOKEN` e rode o deploy de novo. Para um hotfix sem redeploy:

```bash
gcloud run services update back-prices \
  --project="$GCP_PROJECT_ID" \
  --region="$GCP_REGION" \
  --update-env-vars SEFAZ_TOKEN=<jwt>
```

O próximo `terraform apply` reverte para o valor do secret (drift). Quando o token vence, o check responde `502` e o alerta de 401 cai no `DISCORD_WEBHOOK_ALERTS`.

Solução definitiva (futura): guardar o token no Secret Manager e/ou criar um job de refresh com `cmd/govtoken -refresh`, para não depender de deploy por hora.

## 13. Observações

- As secrets do serviço ficam no **state do Terraform** (`gs://<PROJECT_ID>-tf-state`, prefixo `terraform/state/back-prices`) e nas env vars da revisão do Cloud Run. Isso é aceitável enquanto só o dono tem leitura no projeto; se o acesso for compartilhado, migrar para o Secret Manager com `secretKeyRef`.
- O `deploy.yml` é manual de propósito: o `build.yml` valida push/PR, mas produção só muda com disparo explícito.
- Rollback de aplicação é redeploy da revisão anterior no Cloud Run. As migrations são aditivas (`CREATE TABLE IF NOT EXISTS`), então não há passo destrutivo.
