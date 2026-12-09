#!/usr/bin/env bash
# Langfuse 셀프호스팅에 쓸 비밀 값을 무작위로 만들어 같은 폴더의 .env.secret.yaml (Kubernetes Secret)에 쓴다.
# 이미 있으면 덮어쓰지 않는다. 이 파일은 .gitignore 의 `.env.*` 규칙으로 git 에서 제외된다.
# 실행: bash deploy/langfuse/init-secrets.sh   (openssl 필요, Git Bash 에 들어 있다)
set -euo pipefail
cd "$(dirname "$0")"

OUT=.env.secret.yaml
if [ -f "$OUT" ]; then
  echo "$OUT 가 이미 있어 덮어쓰지 않는다. (처음부터 다시 하려면 Pod 와 볼륨을 지운 뒤 이 파일을 지운다)"
  exit 0
fi
command -v openssl >/dev/null || { echo "openssl 이 없다"; exit 1; }

PG=$(openssl rand -hex 16)
MINIO=$(openssl rand -hex 16)
PK="pk-lf-$(openssl rand -hex 16)"
SK="sk-lf-$(openssl rand -hex 16)"
UI_PASSWORD=$(openssl rand -hex 12)

umask 077 # 본인만 읽게 한다
cat > "$OUT" <<YAML
apiVersion: v1
kind: Secret
metadata:
  name: langfuse-secrets
type: Opaque
stringData:
  DATABASE_URL: postgresql://postgres:${PG}@localhost:5432/postgres
  POSTGRES_PASSWORD: ${PG}
  SALT: $(openssl rand -hex 16)
  ENCRYPTION_KEY: $(openssl rand -hex 32)
  NEXTAUTH_SECRET: $(openssl rand -hex 32)
  CLICKHOUSE_PASSWORD: $(openssl rand -hex 16)
  REDIS_AUTH: $(openssl rand -hex 16)
  MINIO_ROOT_PASSWORD: ${MINIO}
  LANGFUSE_S3_EVENT_UPLOAD_SECRET_ACCESS_KEY: ${MINIO}
  LANGFUSE_S3_MEDIA_UPLOAD_SECRET_ACCESS_KEY: ${MINIO}
  LANGFUSE_INIT_PROJECT_PUBLIC_KEY: ${PK}
  LANGFUSE_INIT_PROJECT_SECRET_KEY: ${SK}
  LANGFUSE_INIT_USER_PASSWORD: ${UI_PASSWORD}
YAML

echo "deploy/langfuse/$OUT 를 만들었다."
echo
echo "화면 로그인 (http://localhost:3000)  이메일: admin@example.com  비밀번호: ${UI_PASSWORD}"
echo
echo "아래 세 줄을 프로젝트 루트의 .env 에 넣는다 (이 터미널에서만 보인다):"
echo "LANGFUSE_HOST=http://localhost:3000"
echo "LANGFUSE_PUBLIC_KEY=${PK}"
echo "LANGFUSE_SECRET_KEY=${SK}"
