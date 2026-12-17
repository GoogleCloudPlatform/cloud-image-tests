// Copyright 2026 Google LLC.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package packagedowngrade

import (
	"cmp"
	"fmt"
	"strconv"
	"strings"
)

type versionCompareFunc func(a, b string) (int, error)

type versionScheme struct {
	pm        string
	normalize func(string) string
	compare   versionCompareFunc
	identity  func(string) (string, error)
}

var (
	debVersionScheme = &versionScheme{
		pm:       pkgManagerAPT,
		compare:  compareDebVersions,
		identity: debVersionIdentity,
	}
)

// selectDowngradeTarget chooses the downgrade version from available using
// scheme. If pinned is empty, it returns the highest version strictly less than
// installed (n-1). It fails when no strictly older candidate is available so
// single-version repositories or stale test images are caught explicitly.
// Inputs are normalized (e.g. stripping implicit RPM epoch-0 prefixes) and
// validated against the package manager's version rules before selection.
func selectDowngradeTarget(installed, pinned string, available []string, scheme *versionScheme) (string, error) {
	if scheme == nil || scheme.compare == nil || scheme.identity == nil {
		return "", fmt.Errorf("version scheme must not be nil")
	}
	if installed == "" || installed != strings.TrimSpace(installed) {
		return "", fmt.Errorf("installed version %q must not be empty or have surrounding whitespace", installed)
	}
	if scheme.normalize != nil {
		installed = scheme.normalize(installed)
	}
	if err := validateVersion(scheme.pm, installed); err != nil {
		return "", fmt.Errorf("invalid installed version %q: %w", installed, err)
	}
	if _, err := scheme.compare(installed, installed); err != nil {
		return "", fmt.Errorf("invalid installed version %q: %w", installed, err)
	}

	if pinned != "" {
		if pinned != strings.TrimSpace(pinned) {
			return "", fmt.Errorf("requested target version %q must not have surrounding whitespace", pinned)
		}
		if scheme.normalize != nil {
			pinned = scheme.normalize(pinned)
		}
		if err := validateVersion(scheme.pm, pinned); err != nil {
			return "", fmt.Errorf("invalid target version %q: %w", pinned, err)
		}
		if _, err := scheme.compare(pinned, pinned); err != nil {
			return "", fmt.Errorf("invalid target version %q: %w", pinned, err)
		}
	}

	seen := make(map[string]bool, len(available))
	dedup := make([]string, 0, len(available))
	for _, raw := range available {
		v := strings.TrimSpace(raw)
		if v == "" {
			continue
		}
		if scheme.normalize != nil {
			v = scheme.normalize(v)
		}
		if seen[v] {
			continue
		}
		if err := validateVersion(scheme.pm, v); err != nil {
			return "", fmt.Errorf("invalid available version %q: %w", v, err)
		}
		seen[v] = true
		dedup = append(dedup, v)
	}

	if pinned != "" {
		pinnedID, err := scheme.identity(pinned)
		if err != nil {
			return "", fmt.Errorf("invalid target version %q: %w", pinned, err)
		}
		var exactMatch string
		var equivMatches []string
		for _, candidate := range dedup {
			c, err := scheme.compare(candidate, pinned)
			if err != nil {
				return "", fmt.Errorf("comparing candidate %q with target %q: %w", candidate, pinned, err)
			}
			candID, err := scheme.identity(candidate)
			if err != nil {
				return "", fmt.Errorf("parsing candidate %q: %w", candidate, err)
			}
			if candidate == pinned {
				exactMatch = candidate
			} else if c == 0 && candID == pinnedID {
				equivMatches = append(equivMatches, candidate)
			}
		}
		var matched string
		switch {
		case exactMatch != "":
			matched = exactMatch
		case len(equivMatches) == 1:
			matched = equivMatches[0]
		case len(equivMatches) > 1:
			return "", fmt.Errorf("ambiguous target version %q matches multiple available versions %v", pinned, equivMatches)
		default:
			return "", fmt.Errorf("requested target version %q not found in available versions %v", pinned, dedup)
		}
		c, err := scheme.compare(matched, installed)
		if err != nil {
			return "", fmt.Errorf("comparing target %q with installed %q: %w", matched, installed, err)
		}
		if c >= 0 {
			return "", fmt.Errorf("requested target version %q is not older than installed version %q", matched, installed)
		}
		return matched, nil
	}

	var best string
	for _, candidate := range dedup {
		c, err := scheme.compare(candidate, installed)
		if err != nil {
			return "", fmt.Errorf("comparing candidate %q with installed %q: %w", candidate, installed, err)
		}
		if c >= 0 {
			continue
		}
		if best == "" {
			best = candidate
			continue
		}
		bc, err := scheme.compare(candidate, best)
		if err != nil {
			return "", fmt.Errorf("comparing candidate %q with %q: %w", candidate, best, err)
		}
		if bc > 0 || (bc == 0 && candidate < best) {
			best = candidate
		}
	}
	if best == "" {
		return "", fmt.Errorf("no version strictly older than installed %q found in available versions %v", installed, dedup)
	}
	return best, nil
}

func splitEpochVersionRelease(v string, allowNoneEpoch bool) (epoch, ver, rel string, hasEpoch bool, err error) {
	epoch = "0"
	rest := v
	if idx := strings.IndexByte(rest, ':'); idx != -1 {
		rawEpoch := rest[:idx]
		rest = rest[idx+1:]
		if allowNoneEpoch && rawEpoch == "(none)" {
			epoch = "0"
		} else {
			if rawEpoch == "" || !allDigits(rawEpoch) {
				return "", "", "", false, fmt.Errorf("invalid epoch %q in version %q", rawEpoch, v)
			}
			hasEpoch = true
			epoch = rawEpoch
		}
	}

	if rest == "" {
		return "", "", "", false, fmt.Errorf("empty upstream version in %q", v)
	}

	if idx := strings.LastIndexByte(rest, '-'); idx != -1 {
		ver = rest[:idx]
		rel = rest[idx+1:]
		if ver == "" {
			return "", "", "", false, fmt.Errorf("empty upstream version in %q", v)
		}
		if rel == "" {
			return "", "", "", false, fmt.Errorf("empty release in %q", v)
		}
	} else {
		ver = rest
	}
	return epoch, ver, rel, hasEpoch, nil
}

func validateDebParts(v, ver, rel string, hasEpoch bool) error {
	if !isASCIIDigit(ver[0]) {
		return fmt.Errorf("invalid Debian upstream version %q in %q: must start with a digit", ver, v)
	}
	for i := 0; i < len(ver); i++ {
		b := ver[i]
		if isASCIIAlpha(b) || isASCIIDigit(b) || b == '.' || b == '+' || b == '~' || b == '-' || (b == ':' && hasEpoch) {
			continue
		}
		return fmt.Errorf("invalid character %q in Debian upstream version %q", b, v)
	}
	for i := 0; i < len(rel); i++ {
		b := rel[i]
		if isASCIIAlpha(b) || isASCIIDigit(b) || b == '.' || b == '+' || b == '~' {
			continue
		}
		return fmt.Errorf("invalid character %q in Debian revision %q", b, v)
	}
	return nil
}

func allDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return len(s) > 0
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func isASCIIDigit(b byte) bool {
	return b >= '0' && b <= '9'
}

func compareUnsignedDecimal(a, b string) int {
	a = strings.TrimLeft(a, "0")
	b = strings.TrimLeft(b, "0")
	if c := cmp.Compare(len(a), len(b)); c != 0 {
		return c
	}
	return strings.Compare(a, b)
}

func debCharOrder(b byte, hasChar bool) int {
	if !hasChar {
		return 0
	}
	if b == '~' {
		return -1
	}
	if isASCIIAlpha(b) {
		return int(b)
	}
	return int(b) + 256
}

func compareDebPart(a, b string) int {
	i, j := 0, 0
	for i < len(a) || j < len(b) {
		for (i < len(a) && !isASCIIDigit(a[i])) || (j < len(b) && !isASCIIDigit(b[j])) {
			var ca, cb byte
			hasA := i < len(a) && !isASCIIDigit(a[i])
			hasB := j < len(b) && !isASCIIDigit(b[j])
			if hasA {
				ca = a[i]
			}
			if hasB {
				cb = b[j]
			}
			oa, ob := debCharOrder(ca, hasA), debCharOrder(cb, hasB)
			if c := cmp.Compare(oa, ob); c != 0 {
				return c
			}
			if hasA {
				i++
			}
			if hasB {
				j++
			}
		}
		numStartA := i
		for i < len(a) && isASCIIDigit(a[i]) {
			i++
		}
		numStartB := j
		for j < len(b) && isASCIIDigit(b[j]) {
			j++
		}
		if c := compareUnsignedDecimal(a[numStartA:i], b[numStartB:j]); c != 0 {
			return c
		}
	}
	return 0
}

func parseDebVersion(v string) (epoch, ver, rel string, err error) {
	if err := validateVersion(pkgManagerAPT, v); err != nil {
		return "", "", "", err
	}
	epoch, ver, rel, hasEpoch, err := splitEpochVersionRelease(v, false)
	if err != nil {
		return "", "", "", err
	}
	trimmedEpoch := strings.TrimLeft(epoch, "0")
	if trimmedEpoch != "" {
		if _, err := strconv.ParseUint(trimmedEpoch, 10, 31); err != nil {
			return "", "", "", fmt.Errorf("invalid Debian epoch %q in %q: %w", epoch, v, err)
		}
	}
	if err := validateDebParts(v, ver, rel, hasEpoch); err != nil {
		return "", "", "", err
	}
	return epoch, ver, rel, nil
}

func formatCanonicalEVR(epoch, ver, rel string) string {
	trimmedEpoch := strings.TrimLeft(epoch, "0")
	var b strings.Builder
	if trimmedEpoch != "" {
		b.WriteString(trimmedEpoch)
		b.WriteByte(':')
	} else if strings.IndexByte(ver, ':') != -1 || strings.IndexByte(rel, ':') != -1 {
		b.WriteString("0:")
	}
	b.WriteString(ver)
	if rel != "" {
		b.WriteByte('-')
		b.WriteString(rel)
	}
	return b.String()
}

func debVersionIdentity(v string) (string, error) {
	epoch, ver, rel, err := parseDebVersion(v)
	if err != nil {
		return "", err
	}
	return formatCanonicalEVR(epoch, ver, rel), nil
}

// compareDebVersions compares Debian package versions per Debian Policy 5.6.12.
func compareDebVersions(a, b string) (int, error) {
	ea, va, ra, err := parseDebVersion(a)
	if err != nil {
		return 0, err
	}
	eb, vb, rb, err := parseDebVersion(b)
	if err != nil {
		return 0, err
	}
	if c := compareUnsignedDecimal(ea, eb); c != 0 {
		return c, nil
	}
	if c := compareDebPart(va, vb); c != 0 {
		return c, nil
	}
	return compareDebPart(ra, rb), nil
}
