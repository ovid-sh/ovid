package guest

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestPrivateCreation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private")
	if code := openFile(path, 1|64, 0600); code != -38 {
		t.Fatalf("nonexclusive private create: %d", code)
	}
	fd := openFile(path, 1|64|128, 0600)
	if fd < 0 {
		t.Fatal(fd)
	}
	defer syscall(3, fd, 0, 0, 0, 0, 0)
	// Inspect the actual ACL before writing any data.
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", `
		$ErrorActionPreference = "Stop"
		$acl = [System.IO.File]::GetAccessControl($env:OVID_TEST_PRIVATE)
		$rules = $acl.GetAccessRules($true, $true, [System.Security.Principal.SecurityIdentifier])
		if (!$acl.AreAccessRulesProtected -or $rules.Count -ne 1 -or
		    $rules[0].IdentityReference.Value -ne [System.Security.Principal.WindowsIdentity]::GetCurrent().User.Value -or
		    $rules[0].AccessControlType -ne "Allow") { throw $acl.Sddl }
	`)
	cmd.Env = append(os.Environ(), "OVID_TEST_PRIVATE="+path)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("private ACL: %v %s", err, out)
	}
	if code := syscall(91, fd, 0600, 0, 0, 0, 0); code != 0 {
		t.Fatal(code)
	}
	if code := syscall(91, fd, 0400, 0, 0, 0, 0); code != -38 {
		t.Fatal(code)
	}
	public := path + ".public"
	if err := os.WriteFile(public, nil, 0666); err != nil {
		t.Fatal(err)
	}
	other := openFile(public, 1, 0)
	if other < 0 {
		t.Fatal(other)
	}
	defer syscall(3, other, 0, 0, 0, 0, 0)
	if code := syscall(91, other, 0600, 0, 0, 0, 0); code != -38 {
		t.Fatal(code)
	}
}

func TestDirectoryPermissions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "child")
	if err := makeDir(path, 0770); err == nil {
		t.Fatal("unsupported directory mode accepted")
	}
	if err := makeDir(path, 0755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", `
  $ErrorActionPreference = "Stop"
  $acl = [System.IO.Directory]::GetAccessControl($env:OVID_TEST_DIR)
  $rules = $acl.GetAccessRules($true,$true,[System.Security.Principal.SecurityIdentifier])
  if (!$acl.AreAccessRulesProtected -or $rules.Count -ne 2) {throw $acl.Sddl}
  $owner = [System.Security.Principal.WindowsIdentity]::GetCurrent().User.Value
  foreach ($rule in $rules) {
    if ($rule.IdentityReference.Value -eq $owner) {continue}
    if ($rule.IdentityReference.Value -ne "S-1-1-0" -or
       ($rule.FileSystemRights -band [System.Security.AccessControl.FileSystemRights]::Write)) { throw $acl.Sddl }
  }
 `)
	cmd.Env = append(os.Environ(), "OVID_TEST_DIR="+path)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("directory ACL: %v %s", err, out)
	}
}
