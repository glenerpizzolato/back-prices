# Observabilidade (Grafana Cloud)

O serviço envia **traces**, **métricas** e **logs** para o Grafana Cloud usando OTLP (OpenTelemetry Protocol) sobre HTTP. É o caminho gratuito: o plano Free do Grafana Cloud não exige cartão e não tem infraestrutura para manter — o serviço empurra os dados e o Grafana guarda, consulta e alerta.

O que já está instrumentado:

| Sinal | Origem |
| --- | --- |
| Traces | Toda requisição HTTP (span `GET /health`, `POST /v1/...`), via `otelhttp` |
| Métricas | Runtime Go (heap, GC, goroutines) + duração/contagem das requisições HTTP |
| Logs | Tudo que o serviço escreve com `slog`, espelhado do stdout (Cloud Logging continua funcionando) |

A telemetria é **opt-in**: enquanto `OTEL_EXPORTER_OTLP_ENDPOINT` estiver vazio, nada é enviado e o serviço loga só no stdout. Ela é configurada por variáveis de ambiente padrão do OpenTelemetry, então o mesmo código serve para o Grafana Cloud, um collector próprio ou o Grafana Alloy.

> Cloud Run sobe do zero (`cpu_idle = true`, scale-to-zero): sem requisição não há dado novo. É normal a série ficar reta nos períodos ociosos, e o último lote de spans pode sair só no próximo request ou no `SIGTERM`.

---

## 1. Criar a conta e a stack (grátis)

1. Acesse https://grafana.com e crie uma conta (o plano **Free** é permanente e não pede cartão).
2. Crie uma **stack** (ex: `glener`). Ela já vem com Grafana, Prometheus (Mimir), Loki e Tempo.

## 2. Abrir a tela que dá os dados de conexão

O número do Basic Auth (o `1234567` dos exemplos) é o **Instance ID** da stack, e ele aparece na mesma tela que o endpoint:

1. No portal https://grafana.com, com a organization aberta, clique na stack. A página da stack é `https://grafana.com/orgs/<org>/stacks/<stack-id>` (o número do fim da URL é o stack ID).
   - Caminho pelos menus: **My Account → Stacks →** sua stack.
2. Nessa página, o card **OpenTelemetry** mostra o **Instance ID** (um número) e o endpoint. Clique em **Configure** (ou **Send data**) para abrir o assistente.
   - Não confunda com o Instance ID do card de **Agent Observability**: o OTLP usa o número do card **OpenTelemetry**.
   - Caminho alternativo dentro do Grafana: **Connections → Add new connection → OpenTelemetry → Configure**.
3. O assistente mostra os três dados e um script pronto:
   - **Instance ID** — o número que vai como usuário do Basic Auth (ex: `1234567`).
   - **OTLP endpoint** — específico da região da stack, ex: `https://otlp-gateway-prod-sa-east-1.grafana.net/otlp`. Use exatamente o que a tela mostra.
   - **`OTEL_EXPORTER_OTLP_ENDPOINT`** e **`OTEL_EXPORTER_OTLP_HEADERS`** já montados, com o base64 do `Instance ID:token` incluso.
4. Copie esses dois valores direto do script: é o caminho mais seguro, porque o host do endpoint muda conforme a região e o header já vem no formato certo.

## 3. Gerar a chave (access policy token)

Se o script da tela veio sem token, gere um ali mesmo (a tela tem o botão) ou em https://grafana.com/profile/org → **Security → Access Policies**:

1. **Create access policy**:
   - Nome: `back-prices` (um por serviço ajuda a revogar sem afetar os outros).
   - Realms: `default` (todas as stacks) ou só a sua stack.
   - Scopes: marque **`metrics:write`**, **`logs:write`** e **`traces:write`**. Nada de leitura/admin — só escrita, que é o que o serviço precisa.
2. Dentro da policy, **Add token**:
   - Nome: `back-prices-prd`.
   - Validade: sem expiração ou 1 ano (renove antes se escolher com validade).
3. Copie o token `glc_...` na hora — ele **só aparece uma vez**. Se perder, crie outro e apague o antigo.

O mesmo caminho existe dentro da stack, em **Administration → Cloud access policies**, e leva às mesmas policies.

Se for montar o header na mão, o formato é Basic Auth `Instance ID:token` em base64:

```bash
printf '%s' '1234567:glc_cole_o_token_aqui' | base64 -w0
# OTEL_EXPORTER_OTLP_HEADERS=Authorization=Basic <resultado>
```

> Não monte o base64 "no olho": o token tem hífens e underscores e qualquer caractere trocado vira `401` no envio.

## 4. Rodar local

No `.env`:

```bash
OTEL_EXPORTER_OTLP_ENDPOINT=https://otlp-gateway-prod-sa-east-1.grafana.net/otlp
OTEL_EXPORTER_OTLP_HEADERS=Authorization=Basic MTIzNDU2NzpnbGNfY29sZV9vX3Rva2VuX2FxdWk=
```

Suba o serviço e chame uma rota:

```bash
go run ./cmd/api
curl http://localhost:8080/health
```

No log deve aparecer `telemetry enabled`. Em 30 s a 1 min os dados chegam no Grafana:

- **Explore → Tempo**: troque o data source no seletor do topo (o Explore abre em Prometheus) para o de traces, `grafanacloud-<stack>-traces` (UID `grafanacloud-traces`). O seletor busca pelo **nome** do data source, então digite `grafanacloud` (não `prome`/`tempo`, que é o tipo). Use **Search** com Service Name `back-prices`, ou TraceQL `{resource.service.name="back-prices"}`; período **Last 1 hour**.
- **Explore → Loki**: troque para o data source de logs (`grafanacloud-<stack>-logs`) e consulte `{service_name="back-prices"}`.
- **Explore → Prometheus**: `http_server_request_duration_seconds_count{service_name="back-prices"}`; runtime: `go_goroutines`, `go_memstats_heap_alloc_bytes`.
- Atalho: **Home → Drilldown → Traces** (ou **Application Observability**) lista os serviços que mandaram trace.

> O teste do `scripts/check-telemetry.sh` envia um span com o serviço `back-prices-oteltest`: busque por ele antes de subir a aplicação, para confirmar que o caminho está funcionando.

## 5. Rodar em produção (GitHub Actions → Cloud Run)

O deploy passa as duas variáveis como secrets para o Terraform, que as injeta no Cloud Run:

1. No repositório, **Settings → Secrets and variables → Actions**, no environment **prd** (é o environment usado pelo `deploy.yml`; `gh secret list` sem `--env prd` não mostra esses secrets), crie:
   - `OTEL_EXPORTER_OTLP_ENDPOINT` = o endpoint que a tela da stack mostra (ex: `https://otlp-gateway-prod-sa-east-1.grafana.net/otlp`)
   - `OTEL_EXPORTER_OTLP_HEADERS` = `Authorization=Basic <base64>`
2. Rode o workflow **deploy gcp** (`workflow_dispatch`).

O Terraform (`infra/terraform/main.tf`) vira `OTEL_EXPORTER_OTLP_ENDPOINT` / `OTEL_EXPORTER_OTLP_HEADERS` no container e `SERVICE_VERSION` com a tag da imagem. Com endpoint vazio, nada é enviado — é o estado anterior a configurar isso.

## 6. Custos e limites do Free

O Free do Grafana Cloud cobre o uso de um serviço pequeno com folga (na data desta nota: ~10 mil séries de métricas, 50 GB de logs e 50 GB de traces por mês, com 14 dias de retenção). Os números mudam, então confira https://grafana.com/pricing antes de contar com eles. Passar da cota não gera cobrança automática no Free: a ingestão é limitada.

## 7. Problemas comuns

Rode o diagnóstico antes de subir o serviço — ele valida endpoint, header e envia um span de teste:

```bash
./scripts/check-telemetry.sh
```

| Sintoma | Causa provável |
| --- | --- |
| `telemetry enabled` não aparece | `OTEL_EXPORTER_OTLP_ENDPOINT` vazio (ou `.env` não carregado) |
| `Name or service not known` | endpoint genérico/antigo (ex: `otlp-grafana.net`) em vez do endpoint da região, ex: `https://otlp-gateway-prod-sa-east-1.grafana.net/otlp` |
| `401 invalid token` | token revogado/expirado, de outra stack ou header copiado errado |
| `401 no credentials provided` | header não é base64 de `<Instance ID>:<token>` (mandou o token cru) |
| Header com `Basic SECRET` | é placeholder da página: copie com o botão de copiar ou gere o token de novo (o valor aparece uma vez) |
| `401` com base64 válido | `Instance ID` de outra stack |
| `404` | endpoint sem `/otlp` ou usando a porta gRPC no exporter HTTP |
| Nada aparece em 1 min | intervalo de envio (métricas 30 s, traces/logs em lote) ou serviço ocioso no Cloud Run |
| Logs duplicados | esperado: o stdout (Cloud Logging) e o Loki recebem a mesma linha |

> O token de access policy é longo e a página do Grafana mostra o header pronto **uma vez**, na hora de gerar o token. Depois disso a tela pode exibir `Authorization=Basic SECRET` (placeholder); use o botão de copiar do momento da criação ou gere outro token.

Para desligar sem tirar o código, basta limpar `OTEL_EXPORTER_OTLP_ENDPOINT`.
