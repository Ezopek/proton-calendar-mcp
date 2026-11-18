package runner

import "sort"

// Env builds the environment of a Backend process from an empty set.
// getenv reads the caller's environment and is used only for the few variables
// the platform needs; home is the private directory the process gets as its
// home. Nothing else is copied: not PROTON_*, not TZ, not proxy variables, not
// credentials, not the caller's PATH.
//
//	Linux (and any other Unix): HOME, XDG_CONFIG_HOME (both home), PATH=/usr/bin:/bin,
//	  and LANG and LC_ALL when the caller has them set.
//	Windows: SystemRoot, SystemDrive and windir from the caller; TEMP, TMP,
//	  USERPROFILE, APPDATA and LOCALAPPDATA (all home); PATH=%SystemRoot%\System32
//	  when SystemRoot is known.
//
// The result is sorted so tests can compare it exactly.
func Env(goos string, getenv func(string) string, home string) []string {
	var env []string
	if goos == "windows" {
		for _, k := range []string{"SystemRoot", "SystemDrive", "windir"} {
			if v := getenv(k); v != "" {
				env = append(env, k+"="+v)
			}
		}
		for _, k := range []string{"TEMP", "TMP", "USERPROFILE", "APPDATA", "LOCALAPPDATA"} {
			env = append(env, k+"="+home)
		}
		if root := getenv("SystemRoot"); root != "" {
			env = append(env, `PATH=`+root+`\System32`)
		}
	} else {
		env = append(env, "HOME="+home, "XDG_CONFIG_HOME="+home, "PATH=/usr/bin:/bin")
		for _, k := range []string{"LANG", "LC_ALL"} {
			if v := getenv(k); v != "" {
				env = append(env, k+"="+v)
			}
		}
	}
	sort.Strings(env)
	return env
}
