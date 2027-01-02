package mygoadapter

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"
	"unsafe"

	"github.com/SamuelChung2010/MineGo/core/account"
	"github.com/ebitengine/purego"
	"github.com/egoist/mygo"
)

// Secrets is the login keychain, with one item for each secret.
func Secrets() account.SecretStore {
	m := mygo.Secrets.Service(secretService)
	return newItemStore(m, keychain{m, secretService}, func() (func(), error) {
		dir, err := os.UserConfigDir()
		if err != nil {
			return nil, err
		}
		return fileLock(filepath.Join(dir, "MineGo", "keychain.lock"), lockWait)
	})
}

// keychain adds to MyGo what it lacks (ADR 0015): values over 2560 bytes,
// which is Windows' limit and not the keychain's, and modification times. It
// writes the very items that MyGo writes: generic passwords of the login
// keychain that only the app which made them can read without asking, and
// that iCloud does not get.
type keychain struct {
	mygo.SecretsModule
	service string
}

const (
	errSecItemNotFound  = -25300
	errSecDuplicateItem = -25299

	kCFStringEncodingUTF8 = 0x08000100
)

// securityAPI holds the functions and constants of CoreFoundation and the
// Security framework that are needed. Everything CF is a uintptr.
type securityAPI struct {
	release          func(uintptr)
	newDict          func(alloc uintptr, capacity int, keys, values uintptr) uintptr
	setValue         func(dict, key, value uintptr)
	getValue         func(dict, key uintptr) uintptr
	newString        func(alloc uintptr, b *byte, n int, encoding uint32, external bool) uintptr
	newData          func(alloc uintptr, capacity int) uintptr
	appendData       func(data uintptr, b *byte, n int)
	dataBytes        func(data uintptr) *byte
	dataLen          func(data uintptr) int
	absoluteTime     func(date uintptr) float64
	typeID           func(uintptr) uintptr
	dateTypeID       func() uintptr
	poolPush         func() uintptr
	poolPop          func(uintptr)
	add, copy        func(query uintptr, result *uintptr) int32
	update           func(query, changes uintptr) int32
	dictKeys, values uintptr

	class, genericPassword, attrService, attrAccount, attrLabel uintptr
	valueData, returnAttributes, modificationDate               uintptr
	dataProtection, authUI, authUIFail, cfTrue, cfFalse         uintptr
}

var security = sync.OnceValues(func() (k *securityAPI, err error) {
	// purego panics for a missing symbol.
	defer func() {
		if r := recover(); r != nil {
			k, err = nil, fmt.Errorf("keychain: load the Security framework: %v", r)
		}
	}()
	open := func(path string) uintptr {
		lib, err := purego.Dlopen(path, purego.RTLD_GLOBAL|purego.RTLD_NOW)
		if err != nil {
			panic(err)
		}
		return lib
	}
	cf := open("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation")
	sec := open("/System/Library/Frameworks/Security.framework/Security")
	objc := open("/usr/lib/libobjc.A.dylib")
	symbol := func(lib uintptr, name string) uintptr {
		p, err := purego.Dlsym(lib, name)
		if err != nil {
			panic(err)
		}
		return p
	}
	// A constant is a variable that holds the object.
	constant := func(lib uintptr, name string) uintptr {
		p := symbol(lib, name)
		return **(**uintptr)(unsafe.Pointer(&p))
	}
	k = &securityAPI{
		dictKeys: symbol(cf, "kCFTypeDictionaryKeyCallBacks"), values: symbol(cf, "kCFTypeDictionaryValueCallBacks"),
		cfTrue: constant(cf, "kCFBooleanTrue"), cfFalse: constant(cf, "kCFBooleanFalse"),
		class: constant(sec, "kSecClass"), genericPassword: constant(sec, "kSecClassGenericPassword"),
		attrService: constant(sec, "kSecAttrService"), attrAccount: constant(sec, "kSecAttrAccount"),
		attrLabel: constant(sec, "kSecAttrLabel"), valueData: constant(sec, "kSecValueData"),
		returnAttributes: constant(sec, "kSecReturnAttributes"), modificationDate: constant(sec, "kSecAttrModificationDate"),
		dataProtection: constant(sec, "kSecUseDataProtectionKeychain"),
		authUI:         constant(sec, "kSecUseAuthenticationUI"), authUIFail: constant(sec, "kSecUseAuthenticationUIFail"),
	}
	for name, fn := range map[string]any{
		"CFRelease": &k.release, "CFDictionaryCreateMutable": &k.newDict, "CFDictionarySetValue": &k.setValue,
		"CFDictionaryGetValue": &k.getValue, "CFStringCreateWithBytes": &k.newString, "CFDataCreateMutable": &k.newData,
		"CFDataAppendBytes": &k.appendData, "CFDataGetMutableBytePtr": &k.dataBytes, "CFDataGetLength": &k.dataLen,
		"CFDateGetAbsoluteTime": &k.absoluteTime, "CFGetTypeID": &k.typeID, "CFDateGetTypeID": &k.dateTypeID,
	} {
		purego.RegisterLibFunc(fn, cf, name)
	}
	purego.RegisterLibFunc(&k.add, sec, "SecItemAdd")
	purego.RegisterLibFunc(&k.copy, sec, "SecItemCopyMatching")
	purego.RegisterLibFunc(&k.update, sec, "SecItemUpdate")
	purego.RegisterLibFunc(&k.poolPush, objc, "objc_autoreleasePoolPush")
	purego.RegisterLibFunc(&k.poolPop, objc, "objc_autoreleasePoolPop")
	return k, nil
})

// call runs fn with the API and an autorelease pool, which belongs to a
// thread.
func call(fn func(k *securityAPI) error) error {
	k, err := security()
	if err != nil {
		return err
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	pool := k.poolPush()
	defer k.poolPop(pool)
	return fn(k)
}

// dict returns a dictionary of pairs. Release it.
func (k *securityAPI) dict(pairs ...[2]uintptr) uintptr {
	d := k.newDict(0, 0, k.dictKeys, k.values)
	for _, p := range pairs {
		k.setValue(d, p[0], p[1])
	}
	return d
}

func (k *securityAPI) str(s string) uintptr {
	return k.newString(0, unsafe.StringData(s), len(s), kCFStringEncodingUTF8, false)
}

// query finds the item of service and key in the login keychain, with more.
// Release it.
func (k *securityAPI) query(service, key string, more ...[2]uintptr) uintptr {
	s, a := k.str(service), k.str(key)
	defer k.release(s)
	defer k.release(a)
	return k.dict(append([][2]uintptr{
		{k.class, k.genericPassword}, {k.attrService, s}, {k.attrAccount, a}, {k.dataProtection, k.cfFalse},
	}, more...)...)
}

// secret returns a CFMutableData with value. Call wipe when done.
func (k *securityAPI) secret(value []byte) (data uintptr, wipe func()) {
	data = k.newData(0, 0)
	k.appendData(data, unsafe.SliceData(value), len(value))
	return data, func() {
		clear(unsafe.Slice(k.dataBytes(data), k.dataLen(data)))
		k.release(data)
	}
}

func status(op string, s int32) error {
	switch s {
	case 0:
		return nil
	case errSecItemNotFound:
		return mygo.ErrSecretNotFound
	}
	return fmt.Errorf("keychain: %s failed (OSStatus %d)", op, s)
}

// Set changes the item's value and nothing else, or adds the item.
func (c keychain) Set(key string, value []byte) error {
	if len(value) == 0 {
		return errors.New("keychain: empty value") // an update would keep the old one
	}
	return call(func(k *securityAPI) error {
		data, wipe := k.secret(value)
		defer wipe()
		query := k.query(c.service, key)
		defer k.release(query)
		changes := k.dict([2]uintptr{k.valueData, data})
		defer k.release(changes)
		s := k.update(query, changes)
		if s != errSecItemNotFound {
			return status("update", s)
		}
		label := k.str(c.service)
		defer k.release(label)
		item := k.query(c.service, key, [2]uintptr{k.valueData, data}, [2]uintptr{k.attrLabel, label})
		defer k.release(item)
		if s = k.add(item, nil); s == errSecDuplicateItem {
			// Another process added it since.
			return status("update", k.update(query, changes))
		}
		return status("add", s)
	})
}

// Modified reads the item's attributes, which the keychain does not protect.
func (c keychain) Modified(key string) (t time.Time, err error) {
	err = call(func(k *securityAPI) error {
		query := k.query(c.service, key, [2]uintptr{k.returnAttributes, k.cfTrue}, [2]uintptr{k.authUI, k.authUIFail})
		defer k.release(query)
		var attrs uintptr
		if err := status("look up", k.copy(query, &attrs)); err != nil {
			return err
		}
		if attrs == 0 {
			return errors.New("keychain: no attributes")
		}
		defer k.release(attrs)
		date := k.getValue(attrs, k.modificationDate)
		if date == 0 || k.typeID(date) != k.dateTypeID() {
			return errors.New("keychain: no modification date")
		}
		t = cfTime(k.absoluteTime(date))
		return nil
	})
	return t, err
}

// cfTime converts seconds since 2001.
func cfTime(seconds float64) time.Time {
	return time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(seconds * float64(time.Second)))
}
