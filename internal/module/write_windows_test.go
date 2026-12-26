package module

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"ovid/internal/hostfs"
)

func TestWindowsPrivateStaging(t *testing.T) {
	dir, err := hostfs.BuildDir()
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(t.TempDir(), "source.ov")
	if err = os.WriteFile(path, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	tmp, err := writeTemp(path, []byte("new"), 0, true)
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(tmp)
	check := func(script string) string {
		t.Helper()
		cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", `
			$ErrorActionPreference = "Stop"
			$p=$env:OVID_TEST_SOURCE
			$acl=[System.IO.File]::GetAccessControl($p)
			`+script)
		cmd.Env = append(os.Environ(), "OVID_TEST_SOURCE="+path, "OVID_TEST_STAGE="+tmp, "OVID_TEST_BUILD="+dir)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("ACL: %v %s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	want := check(`
		$user=[System.Security.Principal.WindowsIdentity]::GetCurrent().User
		$stage=[System.IO.File]::GetAccessControl($env:OVID_TEST_STAGE)
		$build=[System.IO.Directory]::GetAccessControl($env:OVID_TEST_BUILD)
		foreach ($sd in @($stage,$build)) {
			$rules=$sd.GetAccessRules($true,$true,[System.Security.Principal.SecurityIdentifier])
			if (!$sd.AreAccessRulesProtected -or $rules.Count -ne 1 -or $rules[0].IdentityReference.Value -ne $user.Value) { throw $sd.Sddl }
		}
		if ($build.Access[0].InheritanceFlags -eq 0) {throw $build.Sddl}
		$acl.SetAccessRuleProtection($true,$false)
		$acl.AddAccessRule([System.Security.AccessControl.FileSystemAccessRule]::new($user,"FullControl","Allow"))
		$acl.AddAccessRule([System.Security.AccessControl.FileSystemAccessRule]::new([System.Security.Principal.SecurityIdentifier]::new("S-1-5-18"),"Read","Allow"))
		[System.IO.File]::SetAccessControl($p,$acl)
		[System.IO.File]::GetAccessControl($p).GetSecurityDescriptorSddlForm("Access")
	`)
	if err = hostfs.Publish(tmp, path); err != nil {
		t.Fatal(err)
	}
	if got := check(`$acl.GetSecurityDescriptorSddlForm("Access")`); got != want || read(t, path) != "new" {
		t.Fatalf("published ACL %q, want %q", got, want)
	}
}
