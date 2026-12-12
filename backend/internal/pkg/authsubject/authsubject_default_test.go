//go:build !unit && !integration

package authsubject

// testInstallationKey provides a default key when running `go test ./internal/pkg/authsubject`
// without -tags=unit or -tags=integration. Because this is a *_test.go file, it is never
// compiled into production binaries.
const testInstallationKey = "000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f"

func init() {
	if err := ConfigureInstallationKey(testInstallationKey); err != nil {
		panic("authsubject: configure test installation key: " + err.Error())
	}
}
