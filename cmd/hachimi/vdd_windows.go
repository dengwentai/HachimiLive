//go:build windows

package main

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	vddReleaseVersion = "25.7.23"
	vddReleaseURL     = "https://github.com/VirtualDrivers/Virtual-Display-Driver/releases/download/25.7.23/VDD.Control.25.7.23.zip"
	vddReleaseSHA256  = "a701f2272e9fcf382849b24f913c6dd07597b3b1116525f2e90182f019609154"
)

func installVirtualDisplayDriver(ctx context.Context) error {
	cacheRoot, err := os.UserCacheDir()
	if err != nil {
		return fmt.Errorf("resolve cache dir: %w", err)
	}
	vddRoot := filepath.Join(cacheRoot, "HachimiLive", "vdd")
	driverDir := filepath.Join(vddRoot, "driver")
	if err := os.MkdirAll(driverDir, 0o755); err != nil {
		return fmt.Errorf("create vdd dir: %w", err)
	}

	zipPath := filepath.Join(vddRoot, fmt.Sprintf("VDD.Control.%s.zip", vddReleaseVersion))
	if err := ensureVerifiedVDDZip(ctx, zipPath); err != nil {
		return err
	}

	if err := extractSignedVDDDriver(zipPath, driverDir, runtime.GOARCH); err != nil {
		return err
	}

	settingsPath := filepath.Join(driverDir, "vdd_settings.xml")
	if raw, err := os.ReadFile(settingsPath); err == nil {
		updated := ensureVDDResolution1280x800(string(raw))
		if err := os.WriteFile(settingsPath, []byte(updated), 0o644); err != nil {
			return fmt.Errorf("update vdd_settings.xml: %w", err)
		}
	}

	scriptPath := filepath.Join(vddRoot, "install_vdd.ps1")
	logPath := filepath.Join(vddRoot, "install.log")
	if err := os.WriteFile(scriptPath, []byte(buildVDDInstallScript()), 0o644); err != nil {
		return fmt.Errorf("write installer script: %w", err)
	}
	_ = os.Remove(logPath)

	psCmd := fmt.Sprintf(
		"$p = Start-Process -FilePath 'powershell.exe' -Verb RunAs -PassThru -Wait -ArgumentList @('-NoProfile','-ExecutionPolicy','Bypass','-File','%s','-DriverDir','%s','-LogFile','%s'); exit $p.ExitCode",
		escapePSLiteral(scriptPath),
		escapePSLiteral(driverDir),
		escapePSLiteral(logPath),
	)
	cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", psCmd)
	out, runErr := cmd.CombinedOutput()
	if runErr != nil {
		detail := strings.TrimSpace(string(out))
		if logBytes, readErr := os.ReadFile(logPath); readErr == nil {
			if logText := strings.TrimSpace(string(logBytes)); logText != "" {
				detail = logText
			}
		}
		if detail != "" {
			return fmt.Errorf("virtual display driver install failed: %s", detail)
		}
		return fmt.Errorf("virtual display driver install cancelled or failed: %w", runErr)
	}
	_ = exec.CommandContext(ctx, "DisplaySwitch.exe", "/extend").Run()
	return nil
}

func ensureVerifiedVDDZip(ctx context.Context, zipPath string) error {
	if ok, _ := verifyFileSHA256(zipPath, vddReleaseSHA256); ok {
		return nil
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, vddReleaseURL, nil)
	if err != nil {
		return fmt.Errorf("create vdd download request: %w", err)
	}
	req.Header.Set("User-Agent", "HachimiLive")

	httpClient := &http.Client{Timeout: 180 * time.Second}
	resp, err := httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("download virtual display driver: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("download virtual display driver: HTTP %d", resp.StatusCode)
	}

	tmpPath := zipPath + ".tmp"
	f, err := os.Create(tmpPath)
	if err != nil {
		return fmt.Errorf("create temp zip: %w", err)
	}
	hasher := sha256.New()
	written, copyErr := io.Copy(io.MultiWriter(f, hasher), io.LimitReader(resp.Body, 256*1024*1024))
	closeErr := f.Close()
	if copyErr != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("save virtual display driver: %w", copyErr)
	}
	if closeErr != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("close temp zip: %w", closeErr)
	}
	if resp.ContentLength > 0 && written != resp.ContentLength {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("vdd zip truncated: got %d bytes, want %d bytes", written, resp.ContentLength)
	}

	gotHash := hex.EncodeToString(hasher.Sum(nil))
	if !strings.EqualFold(gotHash, vddReleaseSHA256) {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("vdd zip sha256 mismatch: got %s, want %s", gotHash, vddReleaseSHA256)
	}

	if err := os.Rename(tmpPath, zipPath); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("commit vdd zip: %w", err)
	}
	return nil
}

func verifyFileSHA256(path, expectedHex string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return false, err
	}
	return strings.EqualFold(hex.EncodeToString(h.Sum(nil)), expectedHex), nil
}

func extractSignedVDDDriver(zipPath, driverDir, goarch string) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return fmt.Errorf("open vdd zip: %w", err)
	}
	defer zr.Close()

	archPrefix := "SignedDrivers/x86/VDD/"
	if goarch == "arm64" {
		archPrefix = "SignedDrivers/ARM64/VDD/"
	}

	foundInf := false
	foundDevcon := false
	for _, entry := range zr.File {
		if entry.FileInfo().IsDir() {
			continue
		}
		name := strings.ReplaceAll(entry.Name, "\\", "/")
		var dstName string
		switch {
		case strings.EqualFold(name, "Dependencies/devcon.exe"):
			dstName = "devcon.exe"
			foundDevcon = true
		case strings.HasPrefix(name, archPrefix):
			dstName = filepath.Base(strings.TrimPrefix(name, archPrefix))
			if strings.EqualFold(dstName, "MttVDD.inf") {
				foundInf = true
			}
		default:
			continue
		}

		dstPath := filepath.Join(driverDir, dstName)
		rc, err := entry.Open()
		if err != nil {
			return fmt.Errorf("open zip entry %s: %w", name, err)
		}
		data, readErr := io.ReadAll(io.LimitReader(rc, 16*1024*1024))
		_ = rc.Close()
		if readErr != nil {
			return fmt.Errorf("read zip entry %s: %w", name, readErr)
		}
		if err := os.WriteFile(dstPath, data, 0o644); err != nil {
			return fmt.Errorf("write %s: %w", dstName, err)
		}
	}

	if !foundInf || !foundDevcon {
		return errors.New("vdd zip missing expected signed driver or devcon.exe")
	}
	return nil
}

func escapePSLiteral(s string) string {
	return strings.ReplaceAll(s, "'", "''")
}

func buildVDDInstallScript() string {
	return `param(
    [Parameter(Mandatory=$true)][string]$DriverDir,
    [Parameter(Mandatory=$true)][string]$LogFile
)
$ErrorActionPreference = "Stop"
Start-Transcript -Path $LogFile -Force | Out-Null
try {
    $regPath = "HKLM:\SOFTWARE\MikeTheTech\VirtualDisplayDriver"
    if (-not (Test-Path $regPath)) {
        New-Item -Path $regPath -Force | Out-Null
    }
    Set-ItemProperty -Path $regPath -Name "VDDPATH" -Value $DriverDir -Type String

    $catFile = Join-Path $DriverDir "mttvdd.cat"
    if (Test-Path $catFile) {
        $sig = Get-AuthenticodeSignature -FilePath $catFile
        if ($sig -and $sig.SignerCertificate) {
            $cerPath = Join-Path $DriverDir "mttvdd_signer.cer"
            [System.IO.File]::WriteAllBytes($cerPath, $sig.SignerCertificate.Export([System.Security.Cryptography.X509Certificates.X509ContentType]::Cert))
            Import-Certificate -FilePath $cerPath -CertStoreLocation "Cert:\LocalMachine\TrustedPublisher" | Out-Null
            Import-Certificate -FilePath $cerPath -CertStoreLocation "Cert:\LocalMachine\Root" | Out-Null
            Remove-Item -Force $cerPath -ErrorAction SilentlyContinue
        }
    }

    $devcon = Join-Path $DriverDir "devcon.exe"
    $inf = Join-Path $DriverDir "MttVDD.inf"

    $statusOut = (& $devcon status "Root\MttVDD" 2>&1 | Out-String)
    if ($statusOut -match "No matching devices found") {
        & $devcon install $inf "Root\MttVDD"
        if ($LASTEXITCODE -ne 0) {
            throw "devcon install exited with code $LASTEXITCODE"
        }
    } else {
        & $devcon update $inf "Root\MttVDD" | Out-Null
        & $devcon enable "Root\MttVDD" | Out-Null
    }
} finally {
    Stop-Transcript | Out-Null
}
`
}
