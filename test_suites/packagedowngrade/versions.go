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
	"fmt"
	"strconv"
	"strings"
)

type versionCompareFunc func(a, b string) (int, error)

// selectDowngradeTarget chooses the downgrade version from available using cmp.
// If pinned is empty, it returns the highest version strictly less than
// installed (n-1). It fails when no strictly older candidate is available so
// single-version repositories or stale test images are caught explicitly.
func selectDowngradeTarget(installed, pinned string, available []string, cmp versionCompareFunc) (string, error) {
	if cmp == nil {
		return "", fmt.Errorf("version comparator must not be nil")
	}
	if installed == "" || installed != strings.TrimSpace(installed) {
		return "", fmt.Errorf("installed version %q must not be empty or have surrounding whitespace", installed)
	}

	seen := make(map[string]bool, len(available))
	dedup := make([]string, 0, len(available))
	for _, raw := range available {
		v := strings.TrimSpace(raw)
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		dedup = append(dedup, v)
	}

	if pinned != "" {
		if pinned != strings.TrimSpace(pinned) {
			return "", fmt.Errorf("requested target version %q must not have surrounding whitespace", pinned)
		}
		matched := ""
		if seen[pinned] {
			matched = pinned
		} else {
			for _, candidate := range dedup {
				c, err := cmp(candidate, pinned)
				if err != nil {
					return "", fmt.Errorf("comparing candidate %q with target %q: %w", candidate, pinned, err)
				}
				if c == 0 {
					matched = candidate
					break
				}
			}
		}
		if matched == "" {
			return "", fmt.Errorf("requested target version %q not found in available versions %v", pinned, dedup)
		}
		c, err := cmp(matched, installed)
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
		c, err := cmp(candidate, installed)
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
		bc, err := cmp(candidate, best)
		if err != nil {
			return "", fmt.Errorf("comparing candidate %q with %q: %w", candidate, best, err)
		}
		if bc > 0 {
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
		hasEpoch = true
		rawEpoch := rest[:idx]
		rest = rest[idx+1:]
		if allowNoneEpoch && rawEpoch == "(none)" {
			epoch = "0"
		} else {
			if rawEpoch == "" || !allDigits(rawEpoch) {
				return "", "", "", false, fmt.Errorf("invalid epoch %q in version %q", rawEpoch, v)
			}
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

func validateRPMParts(v, ver, rel string) error {
	for i := 0; i < len(ver); i++ {
		b := ver[i]
		if isRPMAlnum(b) || b == '.' || b == '+' || b == '~' || b == '^' || b == '_' {
			continue
		}
		return fmt.Errorf("invalid character %q in RPM version %q", b, v)
	}
	for i := 0; i < len(rel); i++ {
		b := rel[i]
		if isRPMAlnum(b) || b == '.' || b == '+' || b == '~' || b == '^' || b == '_' {
			continue
		}
		return fmt.Errorf("invalid character %q in RPM release %q", b, v)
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
	if len(a) != len(b) {
		if len(a) < len(b) {
			return -1
		}
		return 1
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
			if oa != ob {
				if oa < ob {
					return -1
				}
				return 1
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

// compareDebVersions compares Debian package versions per Debian Policy 5.6.12.
func compareDebVersions(a, b string) (int, error) {
	ea, va, ra, hasEa, err := splitEpochVersionRelease(a, false)
	if err != nil {
		return 0, err
	}
	if err := validateDebParts(a, va, ra, hasEa); err != nil {
		return 0, err
	}
	eb, vb, rb, hasEb, err := splitEpochVersionRelease(b, false)
	if err != nil {
		return 0, err
	}
	if err := validateDebParts(b, vb, rb, hasEb); err != nil {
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

func isRPMAlnum(b byte) bool {
	return isASCIIAlpha(b) || isASCIIDigit(b)
}

func compareRPMPart(a, b string) int {
	i, j := 0, 0
	for i < len(a) || j < len(b) {
		for i < len(a) && !isRPMAlnum(a[i]) && a[i] != '~' && a[i] != '^' {
			i++
		}
		for j < len(b) && !isRPMAlnum(b[j]) && b[j] != '~' && b[j] != '^' {
			j++
		}
		if (i < len(a) && a[i] == '~') || (j < len(b) && b[j] == '~') {
			if i >= len(a) || a[i] != '~' {
				return 1
			}
			if j >= len(b) || b[j] != '~' {
				return -1
			}
			i++
			j++
			continue
		}
		if (i < len(a) && a[i] == '^') || (j < len(b) && b[j] == '^') {
			if i >= len(a) {
				return -1
			}
			if j >= len(b) {
				return 1
			}
			if a[i] != '^' {
				return 1
			}
			if b[j] != '^' {
				return -1
			}
			i++
			j++
			continue
		}
		if i >= len(a) || j >= len(b) {
			break
		}
		isNumA := isASCIIDigit(a[i])
		startA, startB := i, j
		if isNumA {
			for i < len(a) && isASCIIDigit(a[i]) {
				i++
			}
			for j < len(b) && isASCIIDigit(b[j]) {
				j++
			}
		} else {
			for i < len(a) && isASCIIAlpha(a[i]) {
				i++
			}
			for j < len(b) && isASCIIAlpha(b[j]) {
				j++
			}
		}
		if startB == j {
			if isNumA {
				return 1
			}
			return -1
		}
		if isNumA {
			if c := compareUnsignedDecimal(a[startA:i], b[startB:j]); c != 0 {
				return c
			}
		} else if c := strings.Compare(a[startA:i], b[startB:j]); c != 0 {
			return c
		}
	}
	if i == len(a) && j == len(b) {
		return 0
	}
	if i == len(a) {
		return -1
	}
	return 1
}

// compareRPMVersions compares RPM EVR strings using rpmvercmp semantics.
func compareRPMVersions(a, b string) (int, error) {
	ea, va, ra, _, err := splitEpochVersionRelease(a, true)
	if err != nil {
		return 0, err
	}
	if err := validateRPMParts(a, va, ra); err != nil {
		return 0, err
	}
	eb, vb, rb, _, err := splitEpochVersionRelease(b, true)
	if err != nil {
		return 0, err
	}
	if err := validateRPMParts(b, vb, rb); err != nil {
		return 0, err
	}
	if c := compareUnsignedDecimal(ea, eb); c != 0 {
		return c, nil
	}
	if c := compareRPMPart(va, vb); c != 0 {
		return c, nil
	}
	return compareRPMPart(ra, rb), nil
}

// normalizeRPMEVR strips implicit epoch prefixes ("(none):" from rpm and "0:"
// from repoquery) so epoch-0 EVRs format consistently across rpm and dnf.
func normalizeRPMEVR(evr string) string {
	s := strings.TrimSpace(evr)
	s = strings.TrimPrefix(s, "(none):")
	s = strings.TrimPrefix(s, "0+:")
	return s
}

type googetVersion struct {
	core       [3]string
	preRelease string
	gsVer      int64
}

func isValidSemVerIdentifiers(s string) bool {
	if s == "" {
		return false
	}
	for _, seg := range strings.Split(s, ".") {
		if seg == "" {
			return false
		}
		for i := 0; i < len(seg); i++ {
			b := seg[i]
			if !isASCIIAlpha(b) && !isASCIIDigit(b) && b != '-' {
				return false
			}
		}
	}
	return true
}

func parseGooGetVersion(raw string) (googetVersion, error) {
	if raw == "" || raw != strings.TrimSpace(raw) {
		return googetVersion{}, fmt.Errorf("invalid GooGet version %q", raw)
	}
	parts := strings.SplitN(raw, "@", 2)
	var gv googetVersion
	if len(parts) == 2 {
		if !allDigits(parts[1]) {
			return googetVersion{}, fmt.Errorf("invalid GooGet spec revision %q in %q", parts[1], raw)
		}
		n, err := strconv.ParseInt(parts[1], 10, 64)
		if err != nil {
			return googetVersion{}, fmt.Errorf("invalid GooGet spec revision in %q: %w", raw, err)
		}
		gv.gsVer = n
	}
	base := parts[0]
	if idx := strings.IndexByte(base, '+'); idx != -1 {
		if !isValidSemVerIdentifiers(base[idx+1:]) {
			return googetVersion{}, fmt.Errorf("invalid GooGet build metadata in %q", raw)
		}
		base = base[:idx]
	}
	if idx := strings.IndexByte(base, '-'); idx != -1 {
		pre := base[idx+1:]
		if !isValidSemVerIdentifiers(pre) {
			return googetVersion{}, fmt.Errorf("invalid GooGet prerelease in %q", raw)
		}
		gv.preRelease = pre
		base = base[:idx]
	}
	nums := strings.Split(base, ".")
	if len(nums) == 0 || len(nums) > 3 {
		return googetVersion{}, fmt.Errorf("invalid GooGet version %q", raw)
	}
	gv.core = [3]string{"0", "0", "0"}
	for i, seg := range nums {
		if !allDigits(seg) {
			return googetVersion{}, fmt.Errorf("non-numeric segment %q in GooGet version %q", seg, raw)
		}
		gv.core[i] = seg
	}
	return gv, nil
}

// compareGooGetVersions compares GooGet versions (major.minor.patch[-pre][+build][@gsver]).
func compareGooGetVersions(a, b string) (int, error) {
	ga, err := parseGooGetVersion(a)
	if err != nil {
		return 0, err
	}
	gb, err := parseGooGetVersion(b)
	if err != nil {
		return 0, err
	}
	for i := 0; i < 3; i++ {
		if c := compareUnsignedDecimal(ga.core[i], gb.core[i]); c != 0 {
			return c, nil
		}
	}
	if ga.preRelease != gb.preRelease {
		if ga.preRelease == "" {
			return 1, nil
		}
		if gb.preRelease == "" {
			return -1, nil
		}
		if c := comparePreRelease(ga.preRelease, gb.preRelease); c != 0 {
			return c, nil
		}
	}
	if ga.gsVer < gb.gsVer {
		return -1, nil
	}
	if ga.gsVer > gb.gsVer {
		return 1, nil
	}
	return 0, nil
}

func comparePreRelease(a, b string) int {
	pa := strings.Split(a, ".")
	pb := strings.Split(b, ".")
	for i := 0; i < len(pa) && i < len(pb); i++ {
		if pa[i] == pb[i] {
			continue
		}
		na, nb := allDigits(pa[i]), allDigits(pb[i])
		switch {
		case na && nb:
			if c := compareUnsignedDecimal(pa[i], pb[i]); c != 0 {
				return c
			}
		case na:
			return -1
		case nb:
			return 1
		default:
			return strings.Compare(pa[i], pb[i])
		}
	}
	if len(pa) < len(pb) {
		return -1
	}
	if len(pa) > len(pb) {
		return 1
	}
	return 0
}
