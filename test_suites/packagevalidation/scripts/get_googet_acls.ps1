# Copyright 2026 Google LLC.
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#     http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

$ErrorActionPreference = 'Stop'

function Get-OptionalItem {
    param([Parameter(Mandatory = $true)][string]$LiteralPath)
    try {
        return Get-Item -LiteralPath $LiteralPath -Force -ErrorAction Stop
    }
    catch [System.Management.Automation.ItemNotFoundException] {
        return $null
    }
}

$root = Join-Path $env:ProgramData 'GooGet'
$reposDir = Join-Path $root 'repos'
$cacheDir = Join-Path $root 'cache'

$targets = New-Object System.Collections.Generic.List[PSCustomObject]
$targets.Add([PSCustomObject]@{ IsRoot = $true; Path = $root })
$targets.Add([PSCustomObject]@{ IsRoot = $false; Path = $reposDir })
$targets.Add([PSCustomObject]@{ IsRoot = $false; Path = $cacheDir })

$rootItem = Get-OptionalItem -LiteralPath $root
if ($null -ne $rootItem -and $rootItem.PSIsContainer -and (($rootItem.Attributes -band [System.IO.FileAttributes]::ReparsePoint) -eq 0)) {
    foreach ($child in @(Get-ChildItem -LiteralPath $root -Force)) {
        if ($child.Name -ieq 'repos' -or $child.Name -ieq 'cache') {
            continue
        }
        $targets.Add([PSCustomObject]@{ IsRoot = $false; Path = $child.FullName })
    }
}

foreach ($dir in @($reposDir, $cacheDir)) {
    $dirItem = Get-OptionalItem -LiteralPath $dir
    if ($null -ne $dirItem -and $dirItem.PSIsContainer -and (($dirItem.Attributes -band [System.IO.FileAttributes]::ReparsePoint) -eq 0)) {
        foreach ($child in @(Get-ChildItem -LiteralPath $dir -Force)) {
            $targets.Add([PSCustomObject]@{ IsRoot = $false; Path = $child.FullName })
        }
    }
}

$sections = [System.Security.AccessControl.AccessControlSections]::Access -bor
            [System.Security.AccessControl.AccessControlSections]::Owner

$results = foreach ($target in $targets) {
    $p = $target.Path
    $item = Get-OptionalItem -LiteralPath $p
    if ($null -eq $item) {
        [PSCustomObject]@{
            IsRoot = [bool]$target.IsRoot
            Path = $p
            Exists = $false
            IsContainer = $false
            IsReparsePoint = $false
            OwnerSid = ''
            AreAccessRulesProtected = $false
            HasUnsupportedAce = $false
            AccessRules = @()
        }
        continue
    }

    $isContainer = [bool]$item.PSIsContainer
    $isReparse = [bool](($item.Attributes -band [System.IO.FileAttributes]::ReparsePoint) -ne 0)
    $ownerSid = ''
    $protected = $false
    $hasUnsupportedAce = $false
    $rules = @()

    if (-not $isReparse) {
        if ($PSVersionTable.PSVersion.Major -lt 6) {
            if ($isContainer) {
                $acl = [System.IO.Directory]::GetAccessControl($p, $sections)
            }
            else {
                $acl = [System.IO.File]::GetAccessControl($p, $sections)
            }
        }
        else {
            $acl = [System.IO.FileSystemAclExtensions]::GetAccessControl($item, $sections)
        }
        $ownerSid = $acl.GetOwner([System.Security.Principal.SecurityIdentifier]).Value
        $protected = [bool]$acl.AreAccessRulesProtected
        $rawDacl = (New-Object System.Security.AccessControl.RawSecurityDescriptor($acl.GetSecurityDescriptorSddlForm('Access'))).DiscretionaryAcl
        if ($null -ne $rawDacl) {
            foreach ($ace in $rawDacl) {
                if ($ace.AceType -ne [System.Security.AccessControl.AceType]::AccessAllowed -and
                    $ace.AceType -ne [System.Security.AccessControl.AceType]::AccessDenied) {
                    $hasUnsupportedAce = $true
                    break
                }
            }
        }
        $rules = @(foreach ($r in $acl.GetAccessRules($true, $true, [System.Security.Principal.SecurityIdentifier])) {
            [PSCustomObject]@{
                Sid = $r.IdentityReference.Value
                AccessControlType = $r.AccessControlType.ToString()
                Rights = [int]$r.FileSystemRights
                IsInherited = [bool]$r.IsInherited
                InheritanceFlags = [int]$r.InheritanceFlags
                PropagationFlags = [int]$r.PropagationFlags
            }
        })
    }

    [PSCustomObject]@{
        IsRoot = [bool]$target.IsRoot
        Path = $p
        Exists = $true
        IsContainer = $isContainer
        IsReparsePoint = $isReparse
        OwnerSid = $ownerSid
        AreAccessRulesProtected = $protected
        HasUnsupportedAce = $hasUnsupportedAce
        AccessRules = $rules
    }
}

ConvertTo-Json -InputObject @($results) -Depth 5 -Compress
