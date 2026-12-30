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
	rpmVersionScheme = &versionScheme{
		pm:        pkgManagerDNF,
		normalize: normalizeRPMEVR,
		compare:   compareRPMVersions,
		identity:  rpmVersionIdentity,
	}
	gooGetVersionScheme = &versionScheme{
		pm:       pkgManagerGooGet,
		compare:  compareGooGetVersions,
		identity: gooGetVersionIdentity,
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

func validateRPMParts(v, ver, rel string) error {
	if !isRPMAlnum(ver[0]) {
		return fmt.Errorf("invalid RPM version %q in %q: must start with an alphanumeric character", ver, v)
	}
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

const maxRawRPMEVRLength = 128 + len("(none):")

func stripRPMEpoch0(v, epoch string, hasEpoch bool) string {
	if (hasEpoch && compareUnsignedDecimal(epoch, "0") == 0) || strings.HasPrefix(v, "(none):") {
		if _, after, ok := strings.Cut(v, ":"); ok {
			return after
		}
	}
	return v
}

func parseRPMVersion(v string) (epoch, ver, rel string, err error) {
	if len(v) > maxRawRPMEVRLength {
		return "", "", "", fmt.Errorf("invalid RPM version %q: exceeds maximum length %d", v, maxRawRPMEVRLength)
	}
	var hasEpoch bool
	epoch, ver, rel, hasEpoch, err = splitEpochVersionRelease(v, true)
	if err != nil {
		return "", "", "", err
	}
	if err := validateRPMParts(v, ver, rel); err != nil {
		return "", "", "", err
	}
	normalized := stripRPMEpoch0(v, epoch, hasEpoch)
	if err := validateVersion(pkgManagerDNF, normalized); err != nil {
		return "", "", "", err
	}
	return epoch, ver, rel, nil
}

func rpmVersionIdentity(v string) (string, error) {
	epoch, ver, rel, err := parseRPMVersion(v)
	if err != nil {
		return "", err
	}
	return formatCanonicalEVR(epoch, ver, rel), nil
}

// compareRPMVersions compares RPM EVR strings using rpmvercmp semantics.
func compareRPMVersions(a, b string) (int, error) {
	ea, va, ra, err := parseRPMVersion(a)
	if err != nil {
		return 0, err
	}
	eb, vb, rb, err := parseRPMVersion(b)
	if err != nil {
		return 0, err
	}
	if c := compareUnsignedDecimal(ea, eb); c != 0 {
		return c, nil
	}
	if c := compareRPMPart(va, vb); c != 0 {
		return c, nil
	}
	if ra == "" && rb == "" {
		return 0, nil
	}
	if ra == "" {
		return -1, nil
	}
	if rb == "" {
		return 1, nil
	}
	return compareRPMPart(ra, rb), nil
}

// normalizeRPMEVR strips a single implicit epoch-0 prefix ("(none):" from rpm
// or "0:"/"00:" from repoquery) from valid RPM EVRs so epoch-0 EVRs format
// consistently across rpm and dnf. Invalid EVRs are returned unchanged (after
// trimming whitespace) so downstream validation fails closed.
func normalizeRPMEVR(evr string) string {
	s := strings.TrimSpace(evr)
	if len(s) > maxRawRPMEVRLength {
		return s
	}
	epoch, ver, rel, hasEpoch, err := splitEpochVersionRelease(s, true)
	if err != nil || validateRPMParts(s, ver, rel) != nil {
		return s
	}
	return stripRPMEpoch0(s, epoch, hasEpoch)
}

type googetVersion struct {
	core       [3]uint64
	preRelease string
	build      string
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

func validateSemVerPreRelease(s string) error {
	if !isValidSemVerIdentifiers(s) {
		return fmt.Errorf("invalid prerelease identifiers %q", s)
	}
	for _, seg := range strings.Split(s, ".") {
		if allDigits(seg) {
			if len(seg) > 1 && seg[0] == '0' {
				return fmt.Errorf("numeric prerelease identifier %q must not have leading zeros", seg)
			}
			if _, err := strconv.ParseUint(seg, 10, 64); err != nil {
				return fmt.Errorf("numeric prerelease identifier %q out of range: %w", seg, err)
			}
		}
	}
	return nil
}

func parseGooGetVersion(raw string) (googetVersion, error) {
	if err := validateVersion(pkgManagerGooGet, raw); err != nil {
		return googetVersion{}, fmt.Errorf("invalid GooGet version %q: %w", raw, err)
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
		build := base[idx+1:]
		if !isValidSemVerIdentifiers(build) {
			return googetVersion{}, fmt.Errorf("invalid GooGet build metadata in %q", raw)
		}
		gv.build = build
		base = base[:idx]
	}
	if idx := strings.IndexByte(base, '-'); idx != -1 {
		pre := base[idx+1:]
		if err := validateSemVerPreRelease(pre); err != nil {
			return googetVersion{}, fmt.Errorf("invalid GooGet prerelease in %q: %w", raw, err)
		}
		gv.preRelease = pre
		base = base[:idx]
	}
	nums := strings.Split(base, ".")
	if len(nums) > 3 {
		return googetVersion{}, fmt.Errorf("invalid GooGet version %q", raw)
	}
	for i, seg := range nums {
		if !allDigits(seg) {
			return googetVersion{}, fmt.Errorf("non-numeric segment %q in GooGet version %q", seg, raw)
		}
		trimmed := strings.TrimLeft(seg, "0")
		if trimmed == "" {
			trimmed = "0"
		}
		n, err := strconv.ParseUint(trimmed, 10, 64)
		if err != nil {
			return googetVersion{}, fmt.Errorf("GooGet version segment %q out of range in %q: %w", seg, raw, err)
		}
		gv.core[i] = n
	}
	return gv, nil
}

func gooGetVersionIdentity(raw string) (string, error) {
	gv, err := parseGooGetVersion(raw)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d.%d.%d", gv.core[0], gv.core[1], gv.core[2])
	if gv.preRelease != "" {
		b.WriteByte('-')
		b.WriteString(gv.preRelease)
	}
	if gv.build != "" {
		b.WriteByte('+')
		b.WriteString(gv.build)
	}
	b.WriteByte('@')
	b.WriteString(strconv.FormatInt(gv.gsVer, 10))
	return b.String(), nil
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
		if c := cmp.Compare(ga.core[i], gb.core[i]); c != 0 {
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
	return cmp.Compare(ga.gsVer, gb.gsVer), nil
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
	return cmp.Compare(len(pa), len(pb))
}
