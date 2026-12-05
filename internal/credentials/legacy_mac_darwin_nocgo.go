//go:build darwin && !cgo

package credentials

import "os"

func decryptSafeStorage(dir string, blob []byte) ([]byte, error) {
	plain, _, err := decryptSafeStorageInRoot(dir, nil, blob)
	return plain, err
}

func decryptSafeStorageInRoot(dir string, root *os.Root, blob []byte) ([]byte, bool, error) {
	service, account, err := macSafeStorageIdentity(dir, root)
	if err != nil {
		return nil, false, err
	}
	readWith := func(svc, acct string) func() ([]byte, error) {
		return func() ([]byte, error) {
			a, err := loadKeychainAPI()
			if err != nil {
				return nil, err
			}
			return a.read(svc, acct, 1, 4096)
		}
	}
	var readLegacy func() ([]byte, error)
	if root != nil && (service != macSafeStorageService || account != macSafeStorageAccount) {
		readLegacy = readWith(macSafeStorageService, macSafeStorageAccount)
	}
	return openMacSafeStorageWithFallback(blob, readWith(service, account), readLegacy)
}

func macSafeStorageSeal(dir string, plaintext []byte, create bool) (string, []byte, error) {
	return macSafeStorageSealInRoot(dir, nil, plaintext, create)
}

func macSafeStorageSealInRoot(dir string, root *os.Root, plaintext []byte, create bool) (string, []byte, error) {
	service, account, err := macSafeStorageIdentity(dir, root)
	if err != nil {
		return "", nil, err
	}
	a, err := loadKeychainAPI()
	if err != nil {
		return "", nil, err
	}
	password, err := getMacSafeStoragePassword(create,
		func() ([]byte, error) { return a.read(service, account, 1, 4096) },
		func(password []byte) error {
			return a.addPassword(service, account, password)
		})
	defer clear(password)
	if err != nil {
		return "", nil, err
	}
	payload, err := sealLegacyMac(plaintext, password)
	return EnvelopeVersion, payload, err
}
