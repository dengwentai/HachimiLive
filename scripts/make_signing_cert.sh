#!/usr/bin/env bash
set -euo pipefail

if [[ "$(uname -s)" != "Darwin" ]]; then
    echo "This script is only supported on macOS." >&2
    exit 1
fi

for cmd in security openssl codesign; do
    if ! command -v "$cmd" >/dev/null 2>&1; then
        echo "$cmd is required in PATH" >&2
        exit 1
    fi
done

CERT_NAME="${1:-HachimiLive Dev}"

if security find-identity -v -p codesigning 2>/dev/null | grep -Fq "\"$CERT_NAME\""; then
    echo "OK: code signing identity \"$CERT_NAME\" already exists. ./scripts/build.sh will pick it up automatically."
    exit 0
fi

CODESIGN_BIN="$(command -v codesign)"
KEYCHAIN="$(security default-keychain -d user | sed -e 's/^[[:space:]]*"//' -e 's/"[[:space:]]*$//')"
if [[ -z "$KEYCHAIN" ]]; then
    echo "Could not resolve default user keychain via security default-keychain." >&2
    exit 1
fi

TMP_DIR="$(mktemp -d)"
chmod 700 "$TMP_DIR"
trap 'rm -rf "$TMP_DIR"' EXIT

cat > "$TMP_DIR/openssl.cnf" <<EOF
[req]
distinguished_name = dn
x509_extensions = v3_codesign
prompt = no

[dn]
CN = ${CERT_NAME}

[v3_codesign]
basicConstraints = critical,CA:FALSE
keyUsage = critical,digitalSignature
extendedKeyUsage = critical,codeSigning
EOF

openssl req -x509 -newkey rsa:2048 -nodes \
    -keyout "$TMP_DIR/key.pem" \
    -out "$TMP_DIR/cert.pem" \
    -days 3650 \
    -config "$TMP_DIR/openssl.cnf" \
    -extensions v3_codesign >/dev/null 2>&1

P12_PASS="$(openssl rand -hex 16)"
if ! openssl pkcs12 -export -legacy \
    -inkey "$TMP_DIR/key.pem" \
    -in "$TMP_DIR/cert.pem" \
    -out "$TMP_DIR/cert.p12" \
    -passout "pass:$P12_PASS" >/dev/null 2>&1; then
    openssl pkcs12 -export \
        -inkey "$TMP_DIR/key.pem" \
        -in "$TMP_DIR/cert.pem" \
        -out "$TMP_DIR/cert.p12" \
        -passout "pass:$P12_PASS" >/dev/null 2>&1
fi

security import "$TMP_DIR/cert.p12" -k "$KEYCHAIN" -P "$P12_PASS" -f pkcs12 -T "$CODESIGN_BIN" >/dev/null
security add-trusted-cert -r trustRoot -p codeSign -k "$KEYCHAIN" "$TMP_DIR/cert.pem"

echo "OK: created and trusted code signing identity \"$CERT_NAME\". ./scripts/build.sh will pick it up automatically."
