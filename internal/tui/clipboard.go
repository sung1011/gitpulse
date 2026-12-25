package tui

import (
	"errors"
	"os/exec"
	"runtime"
	"strings"
)

// copyToClipboard writes text to the OS clipboard using native platform utilities.
var copyToClipboard = defaultCopyToClipboard

func defaultCopyToClipboard(text string) error {
	candidates := clipboardCommands(runtime.GOOS)
	for _, cmdArgs := range candidates {
		path, err := exec.LookPath(cmdArgs[0])
		if err != nil {
			continue
		}
		cmd := exec.Command(path, cmdArgs[1:]...)
		cmd.Stdin = strings.NewReader(text)
		if err := cmd.Run(); err == nil {
			return nil
		}
	}
	return errors.New("未找到可用的系统剪贴板工具（需 pbcopy / wl-copy / xclip / xsel / clip）")
}

func clipboardCommands(goos string) [][]string {
	switch goos {
	case "darwin":
		return [][]string{{"pbcopy"}}
	case "windows":
		return [][]string{{"clip"}}
	default:
		return [][]string{
			{"wl-copy"},
			{"xclip", "-selection", "clipboard"},
			{"xsel", "--clipboard", "--input"},
			{"clip.exe"},
		}
	}
}
