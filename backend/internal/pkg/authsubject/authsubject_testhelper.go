//go:build unit || integration

package authsubject

// testInstallationKey is only compiled into unit/integration test builds.
// Production binaries must call ConfigureInstallationKey during startup.
const testInstallationKey = "000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f"

func init() {
	if err := ConfigureInstallationKey(testInstallationKey); err != nil {
		panic("authsubject: configure test installation key: " + err.Error())
	}
}
