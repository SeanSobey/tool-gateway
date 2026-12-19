package client

import "golang.org/x/sys/windows"

// osProfile is the person's profile folder as the system records it for the
// process's own token (GetUserProfileDirectory, the profile list in the
// registry), never from a variable the caller can set (USERPROFILE, HOME):
// the file rules judge the working folder against it (D153).
func osProfile() (string, error) {
	return windows.GetCurrentProcessToken().GetUserProfileDirectory()
}
