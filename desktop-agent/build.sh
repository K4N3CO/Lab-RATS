#!/bin/bash

# LAB-RATS Desktop Agent Cross-Platform Build Script
set -e

mkdir -p dist

echo "=================================================="
echo "    LAB-RATS DESKTOP AGENT COMPILER"
echo "=================================================="

# Require C2 Server Webhook URL parameter
C2_URL="$1"
if [ -z "$C2_URL" ]; then
    echo "=================================================="
    echo "  [ERROR] C2 Webhook URL is required!"
    echo "  Usage: ./build.sh https://your-c2-server.onrender.com"
    echo "=================================================="
    exit 1
fi

C2_URL=$(echo "$C2_URL" | sed 's/\/*$//')

echo "[+] Baking Targeted C2 Webhook into Binaries: ${C2_URL}"

# 1. Build Windows 64-bit Executable (.exe)
echo "[1/4] Compiling Windows x64 binary..."
GOOS=windows GOARCH=amd64 go build -ldflags="-H windowsgui -s -w -X main.c2ServerURL=${C2_URL}" -o dist/labrats-agent-windows-x64.exe main.go

# 2. Build macOS ARM64 (M1/M2/M3/M4)
echo "[2/4] Compiling macOS ARM64 binary..."
GOOS=darwin GOARCH=arm64 go build -ldflags="-s -w -X main.c2ServerURL=${C2_URL}" -o dist/labrats-agent-mac-arm64 main.go

# 3. Build macOS Intel (x86_64)
echo "[3/4] Compiling macOS x64 binary..."
GOOS=darwin GOARCH=amd64 go build -ldflags="-s -w -X main.c2ServerURL=${C2_URL}" -o dist/labrats-agent-mac-x64 main.go

# 4. Build Linux 64-bit (x86_64)
echo "[4/4] Compiling Linux x64 binary..."
GOOS=linux GOARCH=amd64 go build -ldflags="-s -w -X main.c2ServerURL=${C2_URL}" -o dist/labrats-agent-linux-x64 main.go

echo "=================================================="
echo "[SUCCESS] Cross-Platform Desktop Agent Binaries Ready:"
ls -lh dist/
echo "=================================================="
