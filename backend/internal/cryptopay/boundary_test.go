package cryptopay

import (
	"bytes"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

const (
	modulePrefix            = "github.com/Wei-Shaw/sub2api/"
	cryptopayImportRoot     = "github.com/Wei-Shaw/sub2api/internal/cryptopay"
	cryptopayImportSubPref  = cryptopayImportRoot + "/"
	cryptopayHostImportRoot = "github.com/Wei-Shaw/sub2api/internal/cryptopayhost"
	maxHostBridgeLines      = 600
)

// allowedCryptopayOutboundImports lists the ONLY module-internal packages
// outside internal/cryptopay/... that internal/cryptopay/... may import.
// Both are zero-dependency leaf utility packages.
var allowedCryptopayOutboundImports = map[string]bool{
	"github.com/Wei-Shaw/sub2api/internal/pkg/errors":        true,
	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator": true,
}

var deniedHostBridgePrefixes = []string{
	"github.com/Wei-Shaw/sub2api/internal/handler",
	"github.com/Wei-Shaw/sub2api/internal/server",
	"github.com/Wei-Shaw/sub2api/internal/repository",
}

func backendRootDir(t *testing.T) string {
	t.Helper()
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("failed to resolve boundary_test.go path")
	}
	// .../backend/internal/cryptopay/boundary_test.go -> .../backend
	return filepath.Clean(filepath.Join(filepath.Dir(thisFile), "..", ".."))
}

func hasIntegrationBuildTag(src []byte) bool {
	lines := bytes.Split(src, []byte("\n"))
	for i := 0; i < len(lines) && i < 12; i++ {
		line := strings.TrimSpace(string(lines[i]))
		if strings.HasPrefix(line, "//go:build ") && strings.Contains(line, "integration") {
			return true
		}
		if strings.HasPrefix(line, "package ") {
			break
		}
	}
	return false
}

// TestCryptopayImportBoundary enforces both import directions on every unit
// test run so internal/cryptopay remains cleanly decoupled and standalone-ready:
//  1. Outbound: internal/cryptopay/... must not import internal/handler,
//     internal/server, internal/service, internal/config, internal/notify,
//     internal/payment, internal/repository, internal/cryptopayhost, or ent.
//  2. Inbound: packages outside internal/cryptopay/... must only import the
//     root facade internal/cryptopay, never internal/cryptopay/<subpackage>.
//  3. Host bridge: internal/cryptopayhost stays thin (<600 non-test lines) and
//     never reaches into handler, server, repository, or cryptopay subpackages.
//  4. Sidecar entrypoint: cmd/cryptopay-sidecar imports only internal/cryptopay
//     from this module (proving standalone buildability without monolith deps).
func TestCryptopayImportBoundary(t *testing.T) {
	backendDir := backendRootDir(t)
	fset := token.NewFileSet()

	var (
		violations      []string
		hostBridgeLines int
	)

	err := filepath.WalkDir(backendDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			name := d.Name()
			if name == ".git" || name == "vendor" || name == "node_modules" || name == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".go") {
			return nil
		}

		rel, err := filepath.Rel(backendDir, path)
		if err != nil {
			return err
		}
		relSlash := filepath.ToSlash(rel)
		isTest := strings.HasSuffix(d.Name(), "_test.go")

		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		file, err := parser.ParseFile(fset, path, src, parser.ImportsOnly)
		if err != nil {
			return err
		}

		isCryptopay := relSlash == "internal/cryptopay" || strings.HasPrefix(relSlash, "internal/cryptopay/")
		isHostBridge := relSlash == "internal/cryptopayhost" || strings.HasPrefix(relSlash, "internal/cryptopayhost/")
		isSidecarCmd := strings.HasPrefix(relSlash, "cmd/cryptopay-sidecar/")

		if isHostBridge && !isTest {
			hostBridgeLines += bytes.Count(src, []byte("\n")) + 1
		}

		for _, spec := range file.Imports {
			imp, unquoteErr := strconv.Unquote(spec.Path.Value)
			if unquoteErr != nil || !strings.HasPrefix(imp, modulePrefix) {
				continue
			}

			switch {
			case isCryptopay:
				// Integration-only tests may read migrations fixtures.
				if isTest && hasIntegrationBuildTag(src) {
					continue
				}
				if imp == cryptopayImportRoot || strings.HasPrefix(imp, cryptopayImportSubPref) {
					continue
				}
				if !allowedCryptopayOutboundImports[imp] {
					violations = append(violations, "outbound from "+relSlash+": forbidden import "+imp)
				}

			default:
				if strings.HasPrefix(imp, cryptopayImportSubPref) {
					violations = append(violations, "inbound from "+relSlash+": direct cryptopay subpackage import "+imp+" (route through "+cryptopayImportRoot+")")
				}
				if isHostBridge {
					for _, denied := range deniedHostBridgePrefixes {
						if imp == denied || strings.HasPrefix(imp, denied+"/") {
							violations = append(violations, "host bridge "+relSlash+": forbidden import "+imp)
						}
					}
				}
				if isSidecarCmd && !isTest {
					if imp != cryptopayImportRoot && !allowedCryptopayOutboundImports[imp] {
						violations = append(violations, "sidecar "+relSlash+": forbidden monolith import "+imp)
					}
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk backend dir: %v", err)
	}

	if hostBridgeLines == 0 {
		violations = append(violations, "host bridge "+cryptopayHostImportRoot+" has no non-test Go files")
	} else if hostBridgeLines >= maxHostBridgeLines {
		violations = append(violations, "host bridge "+cryptopayHostImportRoot+" exceeded thin budget: "+strconv.Itoa(hostBridgeLines)+" lines (limit < "+strconv.Itoa(maxHostBridgeLines)+")")
	}

	if len(violations) > 0 {
		t.Fatalf("cryptopay boundary violations:\n  - %s", strings.Join(violations, "\n  - "))
	}
}
