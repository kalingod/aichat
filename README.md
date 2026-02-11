# AgentHub MVP Skeleton

面向你的目标场景：公网服务器集中部署，手机端主控，内网 Agent 主动出站连接。

## 1. 文件说明

- `docker-compose.yml`: 基础服务拓扑（Postgres/Redis/NATS/AgentHub API），可选 Kong/Keycloak。
- `agenthub-api/main.go`: 最小可运行 API（便于先联调，再替换为正式实现）。
- `openapi/agenthub.openapi.yaml`: 目标接口契约草案（正式版）。
- `scripts/deploy_remote.sh`: 上传到服务器并启动容器。
- `scripts/smoke_test.sh`: 基础联通性测试脚本。
- `ops/kong/kong.yaml`: Kong 最小声明式配置。

## 2. 先决条件

- Docker + Docker Compose
- 本地可用 `ssh` + `rsync`
- 一台公网服务器（建议 Ubuntu 22.04+）

## 3. 本地先跑（推荐）

```bash
cp .env.example .env
docker compose up -d --build postgres redis nats agenthub-api
curl -s http://127.0.0.1:8080/health
```

## 4. 上传并在服务器直接跑

### 4.1 一次性上传 + 启动

```bash
./scripts/deploy_remote.sh <user@server_ip> /opt/agenthub
```

示例：

```bash
./scripts/deploy_remote.sh root@203.0.113.10 /opt/agenthub
```

### 4.2 服务器上改基础配置

```bash
ssh <user@server_ip>
cd /opt/agenthub
vim .env
```

至少改：

- `POSTGRES_PASSWORD`
- `ROOT_KEY_SECRET`
- `KEYCLOAK_ADMIN_PASSWORD`（启用 keycloak 才需要）

### 4.3 重启使配置生效

```bash
docker compose up -d --build
docker compose ps
```

## 5. 一键 smoke test

```bash
./scripts/smoke_test.sh http://<server_ip>:8080 <ROOT_KEY_SECRET>
```

示例：

```bash
./scripts/smoke_test.sh http://203.0.113.10:8080 change_me_to_long_random_secret
```

## 6. 关键说明

- 当前 `agenthub-api` 是“可运行联调版”，数据存内存，重启会丢失。
- 当前鉴权是简化模式：
  - Root 操作：`X-Key-Id + X-Root-Secret`
  - Agent 操作：`X-Key-Id + X-Key-Secret`
- `openapi/agenthub.openapi.yaml` 定义的是目标正式协议（HMAC 签名头），后续可按它升级实现。

## 7. 启动增强安全组件（可选）

```bash
docker compose --profile enhanced-security up -d
```

会额外启动：

- `kong`
- `keycloak`
