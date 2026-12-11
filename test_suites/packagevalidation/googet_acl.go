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

package packagevalidation

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/GoogleCloudPlatform/cloud-image-tests/utils"
)

//go:embed scripts/get_googet_acls.ps1
var gooGetACLScripts embed.FS

const (
	sidEveryone              = "S-1-1-0"
	sidOwnerRights           = "S-1-3-4"
	sidAuthenticatedUsers    = "S-1-5-11"
	sidLocalSystem           = "S-1-5-18"
	sidBuiltinAdministrators = "S-1-5-32-544"
	sidBuiltinUsers          = "S-1-5-32-545"
	sidTrustedInstaller      = "S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464"

	// Win32 / .NET FileSystemRights masks.
	maskReadAndExecuteSync uint32 = 0x001200a9 // ReadAndExecute | Synchronize
	maskFullControl        uint32 = 0x001f01ff // FullControl
	maskGenericAll         uint32 = 0x10000000 // GENERIC_ALL
	maskGenericExecute     uint32 = 0x20000000 // GENERIC_EXECUTE
	maskGenericRead        uint32 = 0x80000000 // GENERIC_READ

	maskGenericReadExec     uint32 = maskGenericRead | maskGenericExecute
	maskAllowedUnprivileged uint32 = maskReadAndExecuteSync | maskGenericReadExec

	// .NET System.Security.AccessControl.InheritanceFlags and PropagationFlags.
	inheritFlagContainer              = 1
	inheritFlagObject                 = 2
	inheritFlagsContainerAndObject    = inheritFlagContainer | inheritFlagObject
	propagationFlagNoPropagateInherit = 1
	propagationFlagInheritOnly        = 2
)

var (
	errInvalidACLReport   = errors.New("invalid GooGet ACL report")
	errMissingDirectory   = errors.New("required GooGet directory does not exist")
	errNotDirectory       = errors.New("GooGet root is not a directory")
	errReparsePoint       = errors.New("unexpected reparse point")
	errInheritanceEnabled = errors.New("DACL inheritance enabled")
	errUntrustedOwner     = errors.New("untrusted owner SID")
	errUnsupportedACE     = errors.New("unsupported or conditional ACE")
	errUnexpectedDenyACE  = errors.New("unexpected Deny ACE")
	errUnexpectedACEType  = errors.New("unexpected AccessControlType")
	errDisallowedAccess   = errors.New("disallowed access bits for non-privileged SID")
	errMissingRequiredACE = errors.New("missing required Allow ACE")
)

type gooGetAccessRule struct {
	SID               string `json:"Sid"`
	AccessControlType string `json:"AccessControlType"`
	// PowerShell's [int] cast emits masks with bit 31 set (GENERIC_READ) as negative values.
	Rights           int32 `json:"Rights"`
	IsInherited      bool  `json:"IsInherited"`
	InheritanceFlags int   `json:"InheritanceFlags"`
	PropagationFlags int   `json:"PropagationFlags"`
}

// gooGetEntryACL describes one file or directory entry emitted by scripts/get_googet_acls.ps1.
type gooGetEntryACL struct {
	IsRoot                  bool               `json:"IsRoot"`
	Path                    string             `json:"Path"`
	Exists                  bool               `json:"Exists"`
	IsContainer             bool               `json:"IsContainer"`
	IsReparsePoint          bool               `json:"IsReparsePoint"`
	OwnerSID                string             `json:"OwnerSid"`
	AreAccessRulesProtected bool               `json:"AreAccessRulesProtected"`
	HasUnsupportedACE       bool               `json:"HasUnsupportedAce"`
	AccessRules             []gooGetAccessRule `json:"AccessRules"`
}

func isPrivilegedGooGetSID(sid string) bool {
	return sid == sidBuiltinAdministrators || sid == sidLocalSystem || sid == sidTrustedInstaller
}

func isSystemAffectingDenySID(sid string) bool {
	switch sid {
	case sidBuiltinAdministrators, sidLocalSystem, sidEveryone, sidAuthenticatedUsers, sidBuiltinUsers, sidOwnerRights:
		return true
	}
	return false
}

func hasFullControl(mask uint32) bool {
	return (mask&maskFullControl) == maskFullControl || (mask&maskGenericAll) != 0
}

func hasReadExec(mask uint32) bool {
	return (mask&maskReadAndExecuteSync) == maskReadAndExecuteSync || (mask&maskGenericReadExec) == maskGenericReadExec
}

// validateGooGetEntryACL validates one entry from scripts/get_googet_acls.ps1.
// The GooGet root (acl.IsRoot) must exist as a directory with a protected DACL
// whose required ACEs apply to the root and propagate (OI)(CI) to descendants;
// child directories and files may inherit from the root, and customer-hardened
// child files may omit BUILTIN\Users ReadAndExecute.
func validateGooGetEntryACL(acl gooGetEntryACL) error {
	if !acl.Exists {
		if acl.IsRoot {
			return fmt.Errorf("%w: %q", errMissingDirectory, acl.Path)
		}
		return nil
	}
	if acl.IsRoot && !acl.IsContainer {
		return fmt.Errorf("%w: %q", errNotDirectory, acl.Path)
	}
	if acl.IsReparsePoint {
		return fmt.Errorf("%w: %q", errReparsePoint, acl.Path)
	}
	if acl.IsRoot && !acl.AreAccessRulesProtected {
		return fmt.Errorf("%w: %q", errInheritanceEnabled, acl.Path)
	}
	if !isPrivilegedGooGetSID(acl.OwnerSID) {
		return fmt.Errorf("%w on %q: %q", errUntrustedOwner, acl.Path, acl.OwnerSID)
	}
	if acl.HasUnsupportedACE {
		return fmt.Errorf("%w on %q", errUnsupportedACE, acl.Path)
	}

	var adminsFull, systemFull, usersReadExec bool
	for _, rule := range acl.AccessRules {
		switch rule.AccessControlType {
		case "Deny":
			if isSystemAffectingDenySID(rule.SID) {
				return fmt.Errorf("%w on %q for SID %q", errUnexpectedDenyACE, acl.Path, rule.SID)
			}
		case "Allow":
			mask := uint32(rule.Rights)
			appliesToSelf := (rule.PropagationFlags & propagationFlagInheritOnly) == 0
			propagatesFromRoot := !acl.IsRoot || ((rule.InheritanceFlags&inheritFlagsContainerAndObject) == inheritFlagsContainerAndObject && (rule.PropagationFlags&propagationFlagNoPropagateInherit) == 0)
			if appliesToSelf && propagatesFromRoot {
				if rule.SID == sidBuiltinAdministrators && hasFullControl(mask) {
					adminsFull = true
				}
				if rule.SID == sidLocalSystem && hasFullControl(mask) {
					systemFull = true
				}
				if rule.SID == sidBuiltinUsers && hasReadExec(mask) {
					usersReadExec = true
				}
			}
			if !isPrivilegedGooGetSID(rule.SID) {
				if disallowed := mask &^ maskAllowedUnprivileged; disallowed != 0 {
					return fmt.Errorf("%w on %q: bits %#x (mask %#x) for SID %q", errDisallowedAccess, acl.Path, disallowed, mask, rule.SID)
				}
			}
		default:
			return fmt.Errorf("%w on %q: %q for SID %q", errUnexpectedACEType, acl.Path, rule.AccessControlType, rule.SID)
		}
	}

	if !adminsFull {
		return fmt.Errorf("%w on %q: BUILTIN\\Administrators (%s) FullControl", errMissingRequiredACE, acl.Path, sidBuiltinAdministrators)
	}
	if !systemFull {
		return fmt.Errorf("%w on %q: NT AUTHORITY\\SYSTEM (%s) FullControl", errMissingRequiredACE, acl.Path, sidLocalSystem)
	}
	if acl.IsContainer && !usersReadExec {
		return fmt.Errorf("%w on %q: BUILTIN\\Users (%s) ReadAndExecute", errMissingRequiredACE, acl.Path, sidBuiltinUsers)
	}
	return nil
}

func parseAndValidateGooGetACLs(rawJSON string) error {
	var acls []gooGetEntryACL
	if err := json.Unmarshal([]byte(strings.TrimSpace(rawJSON)), &acls); err != nil {
		return fmt.Errorf("parsing GooGet ACL JSON: %w (%w)", errInvalidACLReport, err)
	}
	if len(acls) == 0 {
		return fmt.Errorf("%w: empty report", errInvalidACLReport)
	}
	var sawRoot bool
	var errs []error
	for _, acl := range acls {
		if acl.IsRoot {
			sawRoot = true
		}
		if err := validateGooGetEntryACL(acl); err != nil {
			errs = append(errs, err)
		}
	}
	if !sawRoot {
		errs = append(errs, fmt.Errorf("%w: missing IsRoot entry", errInvalidACLReport))
	}
	return errors.Join(errs...)
}

func verifyGooGetPermissions(ctx context.Context) error {
	status, err := utils.RunPowershellScript(ctx, gooGetACLScripts, "scripts/get_googet_acls.ps1", nil)
	if err != nil || status.Exitcode != 0 {
		return fmt.Errorf("querying GooGet ACLs (exit %d, err %v): %s", status.Exitcode, err, strings.TrimSpace(status.Stderr))
	}
	return parseAndValidateGooGetACLs(status.Stdout)
}
