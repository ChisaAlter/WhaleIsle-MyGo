package credentials

import "os"

// The OS face is injectable so storage fixtures never touch a real Keychain.
// supported describes compiled support, not whether a user's key is unlocked.
type credentialProvider struct {
	version    string
	backend    string
	supported  bool
	key        func(dir string, create bool) ([]byte, error)
	keyInRoot  func(dir string, root *os.Root, create bool) ([]byte, error)
	seal       func(dir string, plaintext []byte, create bool) (version string, payload []byte, err error)
	sealInRoot func(dir string, root *os.Root, plaintext []byte, create bool) (version string, payload []byte, err error)
}

var credentialOS = platformCredentialProvider()
