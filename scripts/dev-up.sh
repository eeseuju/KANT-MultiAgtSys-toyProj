#!/usr/bin/env bash
# 개발용: Postgres(hr-pg)와 Langfuse(pod langfuse)를 켜고, 준비되면 서버를 실행한다.
# 컨테이너는 서버를 꺼도 계속 떠 있다. 끄려면: podman pod stop langfuse && podman stop hr-pg
set -euo pipefail
cd "$(dirname "$0")/.."

podman start hr-pg >/dev/null
podman pod start langfuse >/dev/null

echo "Postgres 준비 기다리는 중..."
for _ in $(seq 1 30); do podman exec hr-pg pg_isready -q && break; sleep 1; done

# Langfuse 는 처음 켜질 때 1~2분 걸릴 수 있다. 끝내 안 떠도 서버는 켠다(추적만 버려진다).
echo "Langfuse 준비 기다리는 중 (최대 2분)..."
up=
for _ in $(seq 1 60); do
  if curl -fs -o /dev/null http://localhost:3000/api/public/health; then up=1; break; fi
  sleep 2
done
[ -n "$up" ] && echo "Langfuse 준비됨" || echo "경고: Langfuse 가 응답하지 않는다. 추적 없이 서버를 켠다."

# 연봉 MCP 도 같이 켠다(서버가 SALARY_MCP_URL 로 접속한다). go run 은 자식 프로세스를 따로 띄워 kill 이
# 안 먹을 수 있어서, 빌드한 바이너리를 직접 실행한다.
tmp=$(mktemp -d)
go build -o "$tmp/salary-mcp" ./cmd/salary-mcp
"$tmp/salary-mcp" & mcp=$!
trap 'kill $mcp 2>/dev/null; rm -rf "$tmp"' EXIT
sleep 1
go run ./cmd/server
