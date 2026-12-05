//go:build darwin && cgo

package credentials

/*
#cgo LDFLAGS: -framework Security -framework CoreFoundation
#include <Security/Security.h>
#include <CoreFoundation/CoreFoundation.h>
#include <stdlib.h>
#include <string.h>

static CFMutableDictionaryRef legacySafeStorageQuery(const char *service, const char *account) {
 CFStringRef svc = CFStringCreateWithCString(NULL, service, kCFStringEncodingUTF8);
 if (!svc) return NULL;
 CFStringRef acct = CFStringCreateWithCString(NULL, account, kCFStringEncodingUTF8);
 if (!acct) { CFRelease(svc); return NULL; }
 CFMutableDictionaryRef query = CFDictionaryCreateMutable(NULL, 0,
  &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
 if (query) {
  CFDictionarySetValue(query, kSecClass, kSecClassGenericPassword);
  CFDictionarySetValue(query, kSecAttrService, svc);
  CFDictionarySetValue(query, kSecAttrAccount, acct);
 }
 CFRelease(acct);
 CFRelease(svc);
 return query;
}

static OSStatus legacyWhaleRead(const char *service, const char *account, void **out, long *length) {
 CFMutableDictionaryRef query = legacySafeStorageQuery(service, account);
 if (!query) return errSecAllocate;
 CFDictionarySetValue(query, kSecReturnData, kCFBooleanTrue);
 CFDictionarySetValue(query, kSecMatchLimit, kSecMatchLimitOne);
 CFTypeRef result = NULL;
 OSStatus status = SecItemCopyMatching(query, &result);
 CFRelease(query);
 if (status == errSecSuccess) {
  if (!result || CFGetTypeID(result) != CFDataGetTypeID()) status = errSecDecode;
  else {
   *length = CFDataGetLength((CFDataRef)result);
   if (*length <= 0 || *length > 4096) status = errSecDecode;
   else {
    *out = malloc(*length);
    if (!*out) status = errSecAllocate;
    else memcpy(*out, CFDataGetBytePtr((CFDataRef)result), *length);
   }
  }
 }
 if (result) CFRelease(result);
 return status;
}

static OSStatus legacyWhaleAdd(const char *service, const char *account, const void *password, long length) {
 CFMutableDictionaryRef query = legacySafeStorageQuery(service, account);
 if (!query) return errSecAllocate;
 CFDataRef data = CFDataCreate(NULL, password, length);
 if (!data) { CFRelease(query); return errSecAllocate; }
 CFDictionarySetValue(query, kSecValueData, data);
 OSStatus status = SecItemAdd(query, NULL);
 CFRelease(data);
 CFRelease(query);
 return status;
}
*/
import "C"
import (
	"os"
	"unsafe"
)

func readMacSafeStoragePasswordFor(service, account string) ([]byte, error) {
	cSvc := C.CString(service)
	defer C.free(unsafe.Pointer(cSvc))
	cAcct := C.CString(account)
	defer C.free(unsafe.Pointer(cAcct))
	var data unsafe.Pointer
	var length C.long
	status := C.legacyWhaleRead(cSvc, cAcct, &data, &length)
	if data != nil {
		defer func() { C.memset(data, 0, C.size_t(length)); C.free(data) }()
	}
	if err := keychainStatus(status); err != nil {
		return nil, err
	}
	return C.GoBytes(data, C.int(length)), nil
}

func addMacSafeStoragePasswordFor(service, account string, password []byte) error {
	cSvc := C.CString(service)
	defer C.free(unsafe.Pointer(cSvc))
	cAcct := C.CString(account)
	defer C.free(unsafe.Pointer(cAcct))
	data := C.CBytes(password)
	defer func() { C.memset(data, 0, C.size_t(len(password))); C.free(data) }()
	return keychainStatus(C.legacyWhaleAdd(cSvc, cAcct, data, C.long(len(password))))
}

func decryptSafeStorage(dir string, blob []byte) ([]byte, error) {
	plain, _, err := decryptSafeStorageInRoot(dir, nil, blob)
	return plain, err
}

func decryptSafeStorageInRoot(dir string, root *os.Root, blob []byte) ([]byte, bool, error) {
	service, account, err := macSafeStorageIdentity(dir, root)
	if err != nil {
		return nil, false, err
	}
	var readLegacy func() ([]byte, error)
	if root != nil && (service != macSafeStorageService || account != macSafeStorageAccount) {
		readLegacy = func() ([]byte, error) {
			return readMacSafeStoragePasswordFor(macSafeStorageService, macSafeStorageAccount)
		}
	}
	return openMacSafeStorageWithFallback(
		blob,
		func() ([]byte, error) { return readMacSafeStoragePasswordFor(service, account) },
		readLegacy,
	)
}

func macSafeStorageSeal(dir string, plaintext []byte, create bool) (string, []byte, error) {
	return macSafeStorageSealInRoot(dir, nil, plaintext, create)
}

func macSafeStorageSealInRoot(dir string, root *os.Root, plaintext []byte, create bool) (string, []byte, error) {
	service, account, err := macSafeStorageIdentity(dir, root)
	if err != nil {
		return "", nil, err
	}
	password, err := getMacSafeStoragePassword(create,
		func() ([]byte, error) { return readMacSafeStoragePasswordFor(service, account) },
		func(password []byte) error { return addMacSafeStoragePasswordFor(service, account, password) },
	)
	defer clear(password)
	if err != nil {
		return "", nil, err
	}
	payload, err := sealLegacyMac(plaintext, password)
	return EnvelopeVersion, payload, err
}
