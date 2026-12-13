#!/bin/bash

# LAB-RATS Desktop Agent Cross-Platform Build Script
set -e

mkdir -p dist

echo "=================================================="
echo "    LAB-RATS DESKTOP AGENT COMPILER"
echo "=================================================="

# 1. Require C2 Server Webhook URL parameter or prompt
C2_URL="$1"
if [ -z "$C2_URL" ]; then
    read -p "[?] Enter C2 Webhook URL [e.g. https://your-c2-server.onrender.com]: " INPUT_URL
    C2_URL="$INPUT_URL"
    if [ -z "$C2_URL" ]; then
        echo "=================================================="
        echo "  [ERROR] C2 Webhook URL is required!"
        echo "  Usage: ./build.sh https://your-c2-server.onrender.com [PASSCODE] [APP_NAME]"
        echo "=================================================="
        exit 1
    fi
fi

C2_URL=$(echo "$C2_URL" | sed 's/\/*$//')

# 2. C2 Passcode Parameter or Interactive Prompt
C2_PASS="$2"
if [ -z "$C2_PASS" ]; then
    read -p "[?] Enter C2 Operator Passcode [default: admin1337]: " INPUT_PASS
    C2_PASS="${INPUT_PASS:-admin1337}"
fi

# 3. Custom App/Binary Name Parameter or Interactive Prompt
AGENT_NAME="$3"
if [ -z "$AGENT_NAME" ]; then
    read -p "[?] Enter Custom Agent / App Name [default: labrats-agent]: " INPUT_NAME
    AGENT_NAME="${INPUT_NAME:-labrats-agent}"
fi

# Clean agent name (replace spaces with underscores for binary filenames)
SAFE_NAME=$(echo "$AGENT_NAME" | tr ' ' '_')

echo "[+] Baking C2 Webhook into Binaries: ${C2_URL}"
echo "[+] Baking C2 Operator Passcode into Binaries: ${C2_PASS}"
echo "[+] Baking Custom Agent App Name into Binaries: ${AGENT_NAME}"

# 1. Build Windows 64-bit Executable (.exe)
echo "[1/4] Compiling Windows x64 binary..."
GOOS=windows GOARCH=amd64 go build -ldflags="-H windowsgui -s -w -X main.c2ServerURL=${C2_URL} -X main.c2Passcode=${C2_PASS} -X 'main.appName=${AGENT_NAME}'" -o "dist/${SAFE_NAME}-windows-x64.exe" main.go

# 2. Build macOS ARM64 (M1/M2/M3/M4)
echo "[2/4] Compiling macOS ARM64 binary..."
GOOS=darwin GOARCH=arm64 go build -ldflags="-s -w -X main.c2ServerURL=${C2_URL} -X main.c2Passcode=${C2_PASS} -X 'main.appName=${AGENT_NAME}'" -o "dist/${SAFE_NAME}-mac-arm64" main.go

# 3. Build macOS Intel (x86_64)
echo "[3/4] Compiling macOS x64 binary..."
GOOS=darwin GOARCH=amd64 go build -ldflags="-s -w -X main.c2ServerURL=${C2_URL} -X main.c2Passcode=${C2_PASS} -X 'main.appName=${AGENT_NAME}'" -o "dist/${SAFE_NAME}-mac-x64" main.go

# 4. Build Linux 64-bit (x86_64)
echo "[4/4] Compiling Linux x64 binary..."
GOOS=linux GOARCH=amd64 go build -ldflags="-s -w -X main.c2ServerURL=${C2_URL} -X main.c2Passcode=${C2_PASS} -X 'main.appName=${AGENT_NAME}'" -o "dist/${SAFE_NAME}-linux-x64" main.go

echo "=================================================="
echo "[SUCCESS] Cross-Platform Desktop Agent Binaries Ready:"
ls -lh dist/
echo "=================================================="
