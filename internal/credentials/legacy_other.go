//go:build !darwin

package credentials

import "os"

func decryptSafeStorage(dir string, blob []byte) ([]byte, error) {
	plain, _, err := decryptSafeStorageInRoot(dir, nil, blob)
	return plain, err
}

func decryptSafeStorageInRoot(dir string, root *os.Root, blob []byte) ([]byte, bool, error) {
	key, err := loadLocalStateKeyInRoot(dir, root)
	if err != nil {
		return nil, false, err
	}
	plain, err := open(key, blob)
	return plain, false, err
}
