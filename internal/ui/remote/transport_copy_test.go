package remote

import (
	"strings"
	"testing"

	"whaleisle/internal/ui/i18n"
)

func TestNativeTransportExplanationStatesSSHAndPairingBoundary(t *testing.T) {
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(i18n.DefaultLocale) })
	explanation := NativeTransportExplanation()
	combined := strings.Join([]string{explanation.Title, explanation.SSHChannel, explanation.PairingBoundary, explanation.SSHDeletion}, "\n")
	for _, want := range []string{"SSH", "SFTP", "not WebRTC P2P", "not a LAN end-to-end-encrypted phone-pairing channel", "no live paired phone devices"} {
		if !strings.Contains(combined, want) {
			t.Fatalf("transport copy missing %q:\n%s", want, combined)
		}
	}
	for _, forbidden := range []string{"SSH path is end-to-end encrypted", "native path is P2P", "this app provides WebRTC P2P", "this app provides LAN E2EE"} {
		if strings.Contains(combined, forbidden) {
			t.Fatalf("transport copy overclaims security with %q:\n%s", forbidden, combined)
		}
	}
	first := NativeTransportExplanation()
	first.SSHChannel = "mutated"
	if NativeTransportExplanation().SSHChannel == "mutated" {
		t.Fatal("transport explanation is not a fresh immutable copy")
	}
}
