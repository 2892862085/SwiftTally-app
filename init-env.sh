#!/bin/sh
# 只用于全新部署，保留任何已有的站点密钥。
set -eu
umask 077
if [ -e .env ] || [ -L .env ]; then
    echo '.env already exists, keeping your existing settings.' >&2
    exit 1
fi
command -v openssl >/dev/null || { echo 'OpenSSL is required.' >&2; exit 1; }
db_password=$(openssl rand -hex 32)
settings_key=$(openssl rand -hex 32)
storage_secret=$(openssl rand -hex 32)
backup_password=$(openssl rand -hex 32)
set -C
cat > .env <<EOF
POSTGRES_USER=swifttally
POSTGRES_DB=swifttally
POSTGRES_PASSWORD=$db_password
ST_SETTINGS_KEY=$settings_key
ST_STORAGE_SECRET=$storage_secret
ST_BACKUP_PASSWORD=$backup_password
ST_VERSION=0.2.3-bata
WEB_PORT=3000
ST_PUBLIC_URL=http://127.0.0.1:3000
ST_STORAGE_BASE_URL=http://127.0.0.1:3000/storage
ST_SECURE_COOKIE=false
ST_ALLOW_LOCAL_SERVICES=false
EOF
echo 'Created .env. Keep a private copy separate from your backups.'
