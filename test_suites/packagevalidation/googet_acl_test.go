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
	"encoding/json"
	"errors"
	"testing"
)

// rights converts a uint32 access mask to the signed int32 representation emitted by PowerShell's [int] cast.
func rights(mask uint32) int32 {
	return int32(mask)
}

func validRootACL() gooGetEntryACL {
	return gooGetEntryACL{
		IsRoot:                  true,
		Path:                    `C:\ProgramData\GooGet`,
		Exists:                  true,
		IsContainer:             true,
		IsReparsePoint:          false,
		OwnerSID:                sidBuiltinAdministrators,
		AreAccessRulesProtected: true,
		AccessRules: []gooGetAccessRule{
			{SID: sidBuiltinAdministrators, AccessControlType: "Allow", Rights: rights(maskFullControl), InheritanceFlags: inheritFlagsContainerAndObject},
			{SID: sidLocalSystem, AccessControlType: "Allow", Rights: rights(maskFullControl), InheritanceFlags: inheritFlagsContainerAndObject},
			{SID: sidBuiltinUsers, AccessControlType: "Allow", Rights: rights(maskReadAndExecuteSync), InheritanceFlags: inheritFlagsContainerAndObject},
		},
	}
}

func TestParseAndValidateGooGetACLsLiteralScriptOutput(t *testing.T) {
	// Literal JSON matching scripts/get_googet_acls.ps1 output, including negative signed int32 Rights (-1610612736 == 0xa0000000).
	const raw = `[` +
		`{"IsRoot":true,"Path":"C:\\ProgramData\\GooGet","Exists":true,"IsContainer":true,"IsReparsePoint":false,"OwnerSid":"S-1-5-32-544","AreAccessRulesProtected":true,"HasUnsupportedAce":false,"AccessRules":[` +
		`{"Sid":"S-1-5-32-544","AccessControlType":"Allow","Rights":2032127,"IsInherited":false,"InheritanceFlags":3,"PropagationFlags":0},` +
		`{"Sid":"S-1-5-18","AccessControlType":"Allow","Rights":2032127,"IsInherited":false,"InheritanceFlags":3,"PropagationFlags":0},` +
		`{"Sid":"S-1-5-32-545","AccessControlType":"Allow","Rights":-1610612736,"IsInherited":false,"InheritanceFlags":3,"PropagationFlags":0}` +
		`]},` +
		`{"IsRoot":false,"Path":"C:\\ProgramData\\GooGet\\repos","Exists":true,"IsContainer":true,"IsReparsePoint":false,"OwnerSid":"S-1-5-18","AreAccessRulesProtected":false,"HasUnsupportedAce":false,"AccessRules":[` +
		`{"Sid":"S-1-5-32-544","AccessControlType":"Allow","Rights":2032127,"IsInherited":true,"InheritanceFlags":3,"PropagationFlags":0},` +
		`{"Sid":"S-1-5-18","AccessControlType":"Allow","Rights":2032127,"IsInherited":true,"InheritanceFlags":3,"PropagationFlags":0},` +
		`{"Sid":"S-1-5-32-545","AccessControlType":"Allow","Rights":1179817,"IsInherited":true,"InheritanceFlags":3,"PropagationFlags":0}` +
		`]},` +
		`{"IsRoot":false,"Path":"C:\\ProgramData\\GooGet\\googet.exe","Exists":true,"IsContainer":false,"IsReparsePoint":false,"OwnerSid":"S-1-5-32-544","AreAccessRulesProtected":false,"HasUnsupportedAce":false,"AccessRules":[` +
		`{"Sid":"S-1-5-32-544","AccessControlType":"Allow","Rights":2032127,"IsInherited":true,"InheritanceFlags":0,"PropagationFlags":0},` +
		`{"Sid":"S-1-5-18","AccessControlType":"Allow","Rights":2032127,"IsInherited":true,"InheritanceFlags":0,"PropagationFlags":0},` +
		`{"Sid":"S-1-5-32-545","AccessControlType":"Allow","Rights":1179817,"IsInherited":true,"InheritanceFlags":0,"PropagationFlags":0}` +
		`]}` +
		`]`
	if err := parseAndValidateGooGetACLs(raw); err != nil {
		t.Errorf("parseAndValidateGooGetACLs(%s) = %v, want nil", raw, err)
	}
}

func TestParseAndValidateGooGetACLsValid(t *testing.T) {
	genericMasksRoot := validRootACL()
	genericMasksRoot.AccessRules = []gooGetAccessRule{
		{SID: sidBuiltinAdministrators, AccessControlType: "Allow", Rights: rights(maskGenericAll), InheritanceFlags: inheritFlagsContainerAndObject},
		{SID: sidLocalSystem, AccessControlType: "Allow", Rights: rights(maskGenericAll), InheritanceFlags: inheritFlagsContainerAndObject},
		{SID: sidBuiltinUsers, AccessControlType: "Allow", Rights: rights(maskGenericReadExec), InheritanceFlags: inheritFlagsContainerAndObject},
	}

	trustedInstallerRoot := validRootACL()
	trustedInstallerRoot.OwnerSID = sidTrustedInstaller
	trustedInstallerRoot.AccessRules = append(trustedInstallerRoot.AccessRules, gooGetAccessRule{
		SID:               sidTrustedInstaller,
		AccessControlType: "Allow",
		Rights:            rights(maskFullControl),
		InheritanceFlags:  inheritFlagsContainerAndObject,
	})

	nonSystemDenyRoot := validRootACL()
	nonSystemDenyRoot.AccessRules = append(nonSystemDenyRoot.AccessRules, gooGetAccessRule{
		SID:               "S-1-5-21-111-222-333-1005",
		AccessControlType: "Deny",
		Rights:            0x2,
		InheritanceFlags:  inheritFlagsContainerAndObject,
	})

	tests := []struct {
		name string
		acls []gooGetEntryACL
	}{
		{
			name: "standard_root_subdirs_and_customer_hardened_file",
			acls: []gooGetEntryACL{
				validRootACL(),
				{
					Path:        `C:\ProgramData\GooGet\repos`,
					Exists:      true,
					IsContainer: true,
					OwnerSID:    sidLocalSystem,
					AccessRules: []gooGetAccessRule{
						{SID: sidBuiltinAdministrators, AccessControlType: "Allow", Rights: rights(maskFullControl), IsInherited: true, InheritanceFlags: inheritFlagsContainerAndObject},
						{SID: sidLocalSystem, AccessControlType: "Allow", Rights: rights(maskFullControl), IsInherited: true, InheritanceFlags: inheritFlagsContainerAndObject},
						{SID: sidBuiltinUsers, AccessControlType: "Allow", Rights: rights(maskReadAndExecuteSync), IsInherited: true, InheritanceFlags: inheritFlagsContainerAndObject},
					},
				},
				{
					Path:   `C:\ProgramData\GooGet\cache`,
					Exists: false,
				},
				{
					Path:                    `C:\ProgramData\GooGet\googet.conf`,
					Exists:                  true,
					IsContainer:             false,
					OwnerSID:                sidBuiltinAdministrators,
					AreAccessRulesProtected: true,
					AccessRules: []gooGetAccessRule{
						{SID: sidBuiltinAdministrators, AccessControlType: "Allow", Rights: rights(maskFullControl)},
						{SID: sidLocalSystem, AccessControlType: "Allow", Rights: rights(maskFullControl)},
					},
				},
			},
		},
		{
			name: "generic_masks_satisfy_required_aces",
			acls: []gooGetEntryACL{genericMasksRoot},
		},
		{
			name: "trusted_installer_owner_and_ace",
			acls: []gooGetEntryACL{trustedInstallerRoot},
		},
		{
			name: "non_system_deny_ace_allowed",
			acls: []gooGetEntryACL{nonSystemDenyRoot},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := json.Marshal(tc.acls)
			if err != nil {
				t.Fatalf("json.Marshal(%+v) failed: %v", tc.acls, err)
			}
			if err := parseAndValidateGooGetACLs(string(raw)); err != nil {
				t.Errorf("parseAndValidateGooGetACLs(%s) = %v, want nil", raw, err)
			}
		})
	}
}

func TestParseAndValidateGooGetACLsInvalidReport(t *testing.T) {
	nonRootOnly, err := json.Marshal([]gooGetEntryACL{{Path: `C:\ProgramData\GooGet\repos`, Exists: false}})
	if err != nil {
		t.Fatalf("json.Marshal() failed: %v", err)
	}
	tests := []struct {
		name    string
		rawJSON string
	}{
		{name: "malformed_json", rawJSON: "{not-json"},
		{name: "empty_slice", rawJSON: "[]"},
		{name: "missing_root_entry", rawJSON: string(nonRootOnly)},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := parseAndValidateGooGetACLs(tc.rawJSON)
			if !errors.Is(err, errInvalidACLReport) {
				t.Errorf("parseAndValidateGooGetACLs(%q) = %v, want errors.Is(_, %v)", tc.rawJSON, err, errInvalidACLReport)
			}
		})
	}
}

func TestParseAndValidateGooGetACLsInvalidChild(t *testing.T) {
	tests := []struct {
		name    string
		child   gooGetEntryACL
		wantErr error
	}{
		{
			name: "writable_repos_subdirectory",
			child: gooGetEntryACL{
				Path:        `C:\ProgramData\GooGet\repos`,
				Exists:      true,
				IsContainer: true,
				OwnerSID:    sidBuiltinAdministrators,
				AccessRules: []gooGetAccessRule{
					{SID: sidBuiltinAdministrators, AccessControlType: "Allow", Rights: rights(maskFullControl)},
					{SID: sidLocalSystem, AccessControlType: "Allow", Rights: rights(maskFullControl)},
					{SID: sidBuiltinUsers, AccessControlType: "Allow", Rights: rights(maskReadAndExecuteSync | 0x2)},
				},
			},
			wantErr: errDisallowedAccess,
		},
		{
			name: "cache_reparse_point",
			child: gooGetEntryACL{
				Path:           `C:\ProgramData\GooGet\cache`,
				Exists:         true,
				IsContainer:    true,
				IsReparsePoint: true,
			},
			wantErr: errReparsePoint,
		},
		{
			name: "untrusted_owner_on_googet_exe",
			child: gooGetEntryACL{
				Path:        `C:\ProgramData\GooGet\googet.exe`,
				Exists:      true,
				IsContainer: false,
				OwnerSID:    sidBuiltinUsers,
				AccessRules: []gooGetAccessRule{
					{SID: sidBuiltinAdministrators, AccessControlType: "Allow", Rights: rights(maskFullControl)},
					{SID: sidLocalSystem, AccessControlType: "Allow", Rights: rights(maskFullControl)},
				},
			},
			wantErr: errUntrustedOwner,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := json.Marshal([]gooGetEntryACL{validRootACL(), tc.child})
			if err != nil {
				t.Fatalf("json.Marshal() failed: %v", err)
			}
			err = parseAndValidateGooGetACLs(string(raw))
			if !errors.Is(err, tc.wantErr) {
				t.Errorf("parseAndValidateGooGetACLs(%s) = %v, want errors.Is(_, %v)", raw, err, tc.wantErr)
			}
		})
	}
}

func TestParseAndValidateGooGetACLsAggregatesErrors(t *testing.T) {
	reparseCache := gooGetEntryACL{
		Path:           `C:\ProgramData\GooGet\cache`,
		Exists:         true,
		IsContainer:    true,
		IsReparsePoint: true,
	}
	untrustedExe := gooGetEntryACL{
		Path:        `C:\ProgramData\GooGet\googet.exe`,
		Exists:      true,
		IsContainer: false,
		OwnerSID:    sidBuiltinUsers,
		AccessRules: []gooGetAccessRule{
			{SID: sidBuiltinAdministrators, AccessControlType: "Allow", Rights: rights(maskFullControl)},
			{SID: sidLocalSystem, AccessControlType: "Allow", Rights: rights(maskFullControl)},
		},
	}
	raw, err := json.Marshal([]gooGetEntryACL{validRootACL(), reparseCache, untrustedExe})
	if err != nil {
		t.Fatalf("json.Marshal() failed: %v", err)
	}
	err = parseAndValidateGooGetACLs(string(raw))
	if !errors.Is(err, errReparsePoint) || !errors.Is(err, errUntrustedOwner) {
		t.Errorf("parseAndValidateGooGetACLs(%s) = %v, want errors matching both %v and %v", raw, err, errReparsePoint, errUntrustedOwner)
	}
}

func TestValidateGooGetEntryACLState(t *testing.T) {
	missingRoot := validRootACL()
	missingRoot.Exists = false

	notContainer := validRootACL()
	notContainer.IsContainer = false

	reparseDir := validRootACL()
	reparseDir.IsRoot = false
	reparseDir.IsReparsePoint = true

	unprotectedRoot := validRootACL()
	unprotectedRoot.AreAccessRulesProtected = false

	callbackACE := validRootACL()
	callbackACE.HasUnsupportedACE = true

	tests := []struct {
		name    string
		acl     gooGetEntryACL
		wantErr error
	}{
		{name: "missing_required_root", acl: missingRoot, wantErr: errMissingDirectory},
		{name: "regular_file_at_root", acl: notContainer, wantErr: errNotDirectory},
		{name: "reparse_point_junction", acl: reparseDir, wantErr: errReparsePoint},
		{name: "unprotected_root_dacl", acl: unprotectedRoot, wantErr: errInheritanceEnabled},
		{name: "unsupported_callback_ace", acl: callbackACE, wantErr: errUnsupportedACE},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := validateGooGetEntryACL(tc.acl)
			if !errors.Is(err, tc.wantErr) {
				t.Errorf("validateGooGetEntryACL(%+v) = %v, want errors.Is(_, %v)", tc.acl, err, tc.wantErr)
			}
		})
	}
}

func TestValidateGooGetEntryACLOwner(t *testing.T) {
	tests := []struct {
		name     string
		ownerSID string
	}{
		{name: "builtin_users_owner", ownerSID: sidBuiltinUsers},
		{name: "local_user_owner", ownerSID: "S-1-5-21-111-222-333-1001"},
		{name: "empty_owner", ownerSID: ""},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			acl := validRootACL()
			acl.OwnerSID = tc.ownerSID
			err := validateGooGetEntryACL(acl)
			if !errors.Is(err, errUntrustedOwner) {
				t.Errorf("validateGooGetEntryACL(%+v) = %v, want errors.Is(_, %v)", acl, err, errUntrustedOwner)
			}
		})
	}
}

func TestValidateGooGetEntryACLRequiredRules(t *testing.T) {
	tests := []struct {
		name  string
		rules []gooGetAccessRule
	}{
		{
			name: "missing_administrators_full_control",
			rules: []gooGetAccessRule{
				{SID: sidBuiltinAdministrators, AccessControlType: "Allow", Rights: rights(maskReadAndExecuteSync), InheritanceFlags: inheritFlagsContainerAndObject},
				{SID: sidLocalSystem, AccessControlType: "Allow", Rights: rights(maskFullControl), InheritanceFlags: inheritFlagsContainerAndObject},
				{SID: sidBuiltinUsers, AccessControlType: "Allow", Rights: rights(maskReadAndExecuteSync), InheritanceFlags: inheritFlagsContainerAndObject},
			},
		},
		{
			name: "missing_system_full_control",
			rules: []gooGetAccessRule{
				{SID: sidBuiltinAdministrators, AccessControlType: "Allow", Rights: rights(maskFullControl), InheritanceFlags: inheritFlagsContainerAndObject},
				{SID: sidBuiltinUsers, AccessControlType: "Allow", Rights: rights(maskReadAndExecuteSync), InheritanceFlags: inheritFlagsContainerAndObject},
			},
		},
		{
			name: "missing_users_read_execute_on_directory",
			rules: []gooGetAccessRule{
				{SID: sidBuiltinAdministrators, AccessControlType: "Allow", Rights: rights(maskFullControl), InheritanceFlags: inheritFlagsContainerAndObject},
				{SID: sidLocalSystem, AccessControlType: "Allow", Rights: rights(maskFullControl), InheritanceFlags: inheritFlagsContainerAndObject},
			},
		},
		{
			name: "inherit_only_administrators_ace",
			rules: []gooGetAccessRule{
				{SID: sidBuiltinAdministrators, AccessControlType: "Allow", Rights: rights(maskFullControl), InheritanceFlags: inheritFlagsContainerAndObject, PropagationFlags: propagationFlagInheritOnly},
				{SID: sidLocalSystem, AccessControlType: "Allow", Rights: rights(maskFullControl), InheritanceFlags: inheritFlagsContainerAndObject},
				{SID: sidBuiltinUsers, AccessControlType: "Allow", Rights: rights(maskReadAndExecuteSync), InheritanceFlags: inheritFlagsContainerAndObject},
			},
		},
		{
			name: "non_propagating_root_ace",
			rules: []gooGetAccessRule{
				{SID: sidBuiltinAdministrators, AccessControlType: "Allow", Rights: rights(maskFullControl), InheritanceFlags: inheritFlagContainer},
				{SID: sidLocalSystem, AccessControlType: "Allow", Rights: rights(maskFullControl), InheritanceFlags: inheritFlagsContainerAndObject},
				{SID: sidBuiltinUsers, AccessControlType: "Allow", Rights: rights(maskReadAndExecuteSync), InheritanceFlags: inheritFlagsContainerAndObject},
			},
		},
		{
			name: "no_propagate_inherit_root_ace",
			rules: []gooGetAccessRule{
				{SID: sidBuiltinAdministrators, AccessControlType: "Allow", Rights: rights(maskFullControl), InheritanceFlags: inheritFlagsContainerAndObject, PropagationFlags: propagationFlagNoPropagateInherit},
				{SID: sidLocalSystem, AccessControlType: "Allow", Rights: rights(maskFullControl), InheritanceFlags: inheritFlagsContainerAndObject},
				{SID: sidBuiltinUsers, AccessControlType: "Allow", Rights: rights(maskReadAndExecuteSync), InheritanceFlags: inheritFlagsContainerAndObject},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			acl := validRootACL()
			acl.AccessRules = tc.rules
			err := validateGooGetEntryACL(acl)
			if !errors.Is(err, errMissingRequiredACE) {
				t.Errorf("validateGooGetEntryACL(%+v) = %v, want errors.Is(_, %v)", acl, err, errMissingRequiredACE)
			}
		})
	}
}

func TestValidateGooGetEntryACLDenyRules(t *testing.T) {
	tests := []struct {
		name    string
		denySID string
	}{
		{name: "deny_on_administrators", denySID: sidBuiltinAdministrators},
		{name: "deny_on_system", denySID: sidLocalSystem},
		{name: "deny_on_everyone", denySID: sidEveryone},
		{name: "deny_on_authenticated_users", denySID: sidAuthenticatedUsers},
		{name: "deny_on_builtin_users", denySID: sidBuiltinUsers},
		{name: "deny_on_owner_rights", denySID: sidOwnerRights},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			acl := validRootACL()
			acl.AccessRules = append(acl.AccessRules, gooGetAccessRule{
				SID:               tc.denySID,
				AccessControlType: "Deny",
				Rights:            0x2,
			})
			err := validateGooGetEntryACL(acl)
			if !errors.Is(err, errUnexpectedDenyACE) {
				t.Errorf("validateGooGetEntryACL(%+v) = %v, want errors.Is(_, %v)", acl, err, errUnexpectedDenyACE)
			}
		})
	}
}

func TestValidateGooGetEntryACLUnexpectedControlType(t *testing.T) {
	acl := validRootACL()
	acl.AccessRules = append(acl.AccessRules, gooGetAccessRule{
		SID:               sidBuiltinAdministrators,
		AccessControlType: "Audit",
		Rights:            rights(maskFullControl),
	})
	err := validateGooGetEntryACL(acl)
	if !errors.Is(err, errUnexpectedACEType) {
		t.Errorf("validateGooGetEntryACL(%+v) = %v, want errors.Is(_, %v)", acl, err, errUnexpectedACEType)
	}
}

func TestValidateGooGetEntryACLUnprivilegedWrite(t *testing.T) {
	tests := []struct {
		name      string
		sid       string
		extraMask uint32
	}{
		{name: "users_write_data_create_files", sid: sidBuiltinUsers, extraMask: 0x00000002},
		{name: "users_append_data_create_dirs", sid: sidBuiltinUsers, extraMask: 0x00000004},
		{name: "users_write_extended_attrs", sid: sidBuiltinUsers, extraMask: 0x00000010},
		{name: "users_delete_child", sid: sidBuiltinUsers, extraMask: 0x00000040},
		{name: "users_write_attributes", sid: sidBuiltinUsers, extraMask: 0x00000100},
		{name: "users_delete", sid: sidBuiltinUsers, extraMask: 0x00010000},
		{name: "users_write_dac", sid: sidBuiltinUsers, extraMask: 0x00040000},
		{name: "users_write_owner", sid: sidBuiltinUsers, extraMask: 0x00080000},
		{name: "creator_owner_generic_all", sid: "S-1-3-0", extraMask: maskGenericAll},
		{name: "authenticated_users_generic_write", sid: sidAuthenticatedUsers, extraMask: 0x40000000},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			acl := validRootACL()
			mask := maskReadAndExecuteSync | tc.extraMask
			acl.AccessRules = append(acl.AccessRules, gooGetAccessRule{
				SID:               tc.sid,
				AccessControlType: "Allow",
				Rights:            rights(mask),
			})
			err := validateGooGetEntryACL(acl)
			if !errors.Is(err, errDisallowedAccess) {
				t.Errorf("validateGooGetEntryACL(%+v) = %v, want errors.Is(_, %v)", acl, err, errDisallowedAccess)
			}
		})
	}
}
