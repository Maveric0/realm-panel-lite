#!/usr/bin/env bash
# Generate the private CA and certificates for realm-dbgate (mutual TLS in
# front of MySQL). Run once; keep ca.key offline.
#   tools/gen-db-certs.sh <output-dir>
# Produces: ca.pem ca.key  server.pem server.key (for the DB server)
#           client.pem client.key (for the panel: db.cert, db.key)
set -euo pipefail
out=${1:?usage: gen-db-certs.sh <output-dir>}
mkdir -p "$out"; cd "$out"; umask 077
[[ -e ca.key ]] && { echo "$out/ca.key already exists; refusing to overwrite" >&2; exit 1; }
openssl ecparam -name prime256v1 -genkey -noout -out ca.key
openssl req -x509 -new -key ca.key -sha256 -days 3650 -subj "/CN=realm-panel db CA" -out ca.pem
mk() { # name cn ext
  openssl ecparam -name prime256v1 -genkey -noout -out "$1.key"
  openssl req -new -key "$1.key" -subj "/CN=$2" -out "$1.csr"
  printf '%s\n' "$3" > "$1.ext"
  openssl x509 -req -in "$1.csr" -CA ca.pem -CAkey ca.key -CAcreateserial -sha256 -days 3650 -extfile "$1.ext" -out "$1.pem" 2>/dev/null
  rm -f "$1.csr" "$1.ext"
}
mk server realm-dbgate "subjectAltName=DNS:realm-dbgate
extendedKeyUsage=serverAuth"
mk client realm-panel "extendedKeyUsage=clientAuth"
rm -f ca.srl
chmod 600 *.key; chmod 644 *.pem
openssl verify -CAfile ca.pem server.pem client.pem
