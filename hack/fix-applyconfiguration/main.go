/*
Copyright © 2026 Infrawaves. All rights reserved.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package main

import (
	"bytes"
	"fmt"
	"go/format"
	"os"
	"path/filepath"
	"regexp"
)

const (
	utilsPath      = "pkg/api/v1alpha1/applyconfiguration/utils.go"
	badImportRoot  = `github.com\infrawaves-venus\container-rootfs-quota\pkg\api\v1alpha1\applyconfiguration`
	goodImportRoot = "github.com/infrawaves-venus/container-rootfs-quota/pkg/api/v1alpha1/applyconfiguration"
)

var badPackageLine = regexp.MustCompile(`(?m)^package github\.com\\infrawaves-venus\\container-rootfs-quota\\pkg\\api\\v1alpha1\\applyconfiguration$`)

func main() {
	path := filepath.Clean(filepath.FromSlash(utilsPath))
	raw, err := os.ReadFile(path)
	if err != nil {
		exitf("read %s: %v", path, err)
	}

	fixed := badPackageLine.ReplaceAll(raw, []byte("package applyconfiguration"))
	fixed = bytes.ReplaceAll(fixed, []byte(badImportRoot), []byte(goodImportRoot))

	formatted, err := format.Source(fixed)
	if err != nil {
		exitf("format %s after normalization: %v", path, err)
	}
	// #nosec G306 G703 -- path is derived from a hard-coded constant and generated Go source is non-sensitive and meant to be world-readable.
	if err := os.WriteFile(path, formatted, 0o644); err != nil {
		exitf("write %s: %v", path, err)
	}
}

func exitf(format string, args ...any) {
	_, _ = fmt.Fprintf(os.Stderr, format+"\n", args...)
	os.Exit(1)
}
