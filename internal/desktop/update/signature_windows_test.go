//go:build windows

package update

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestPowerShellEnvIsolation(t *testing.T) {
	tmp := t.TempDir()
	target := filepath.Join(tmp, "C:\\Users\\用户 O'Brien\\WhaleIsle\u2019;calc.exe")
	env := isolatedPowerShellEnv([]string{
		"PATH=C:\\Windows\\System32",
		"PSModuleAnalysisCachePath=C:\\repo\\bad\\ModuleAnalysisCache",
		"WHALEISLE_SIG_TARGET=C:\\attacker\\spoof.exe",
		"whaleisle_sig_target=C:\\attacker\\spoof-lower.exe",
	}, tmp, target)

	var cacheVal string
	var targetVals []string
	var hasTemp bool
	for _, entry := range env {
		if k, v, ok := strings.Cut(entry, "="); ok {
			if strings.EqualFold(k, "PSModuleAnalysisCachePath") {
				cacheVal = v
			}
			if strings.EqualFold(k, authenticodeProbeEnvVar) {
				targetVals = append(targetVals, v)
			}
			if strings.EqualFold(k, "TEMP") {
				hasTemp = true
			}
		}
	}
	if !strings.HasPrefix(strings.ToLower(cacheVal), strings.ToLower(filepath.Clean(tmp))) {
		t.Fatalf("expected isolated PSModuleAnalysisCachePath inside %q, got %q", tmp, cacheVal)
	}
	if !hasTemp {
		t.Fatal("expected fallback TEMP inside isolated env")
	}
	if len(targetVals) != 1 || targetVals[0] != target {
		t.Fatalf("expected single overridden %s=%q, got %v", authenticodeProbeEnvVar, target, targetVals)
	}
}

func TestAuthenticodeProbeScriptIsConstantAndUsesEnv(t *testing.T) {
	if !strings.Contains(authenticodeProbeScript, "Get-AuthenticodeSignature -LiteralPath $env:"+authenticodeProbeEnvVar) {
		t.Fatalf("expected probe script to read $env:%s, got:\n%s", authenticodeProbeEnvVar, authenticodeProbeScript)
	}
	if strings.Contains(authenticodeProbeScript, "%s") || strings.Contains(authenticodeProbeScript, "-LiteralPath '") {
		t.Fatalf("probe script must not interpolate path into single-quoted PowerShell literal:\n%s", authenticodeProbeScript)
	}
}
