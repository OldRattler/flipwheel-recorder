package main

import (
	"bytes"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"
)

const taskName = "FlipWheel Prices"

type blob struct {
	size uint32
	data *byte
}

var (
	crypt32     = syscall.NewLazyDLL("crypt32.dll")
	user32      = syscall.NewLazyDLL("user32.dll")
	procProtect = crypt32.NewProc("CryptProtectData")
	procOpen    = crypt32.NewProc("CryptUnprotectData")
	shell32     = syscall.NewLazyDLL("shell32.dll")
	procRun     = shell32.NewProc("ShellExecuteW")
	procFolder  = shell32.NewProc("SHGetFolderPathW")
	procBox     = user32.NewProc("MessageBoxW")
)

// protect encrypts with the Windows account's own key, so the file is useless to anyone else.
func protect(b []byte) ([]byte, error) { return crypt(b, true) }

func unprotect(b []byte) ([]byte, error) {
	out, err := crypt(b, false)
	if err != nil {
		return nil, errors.New("the saved Blizzard key can't be read. Run FlipWheel Setup again and paste it again")
	}
	return out, nil
}

func crypt(b []byte, seal bool) ([]byte, error) {
	if len(b) == 0 {
		return nil, errors.New("empty")
	}
	in, out := blob{uint32(len(b)), &b[0]}, blob{}
	proc := procOpen
	if seal {
		proc = procProtect
	}
	const noPrompt = 1
	ok, _, err := proc.Call(uintptr(unsafe.Pointer(&in)), 0, 0, 0, 0, noPrompt, uintptr(unsafe.Pointer(&out)))
	if ok == 0 {
		return nil, err
	}
	defer syscall.LocalFree(syscall.Handle(unsafe.Pointer(out.data)))
	return bytes.Clone(unsafe.Slice(out.data, out.size)), nil
}

func startImport() {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	const detached = 0x8
	cmd := exec.Command(exe, "import")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: detached}
	if cmd.Start() == nil {
		cmd.Process.Release()
	}
}

func messageBox(title, text string, bad bool) {
	const info, warning, foreground = 0x40, 0x30, 0x10000
	flags := uintptr(info | foreground)
	if bad {
		flags = warning | foreground
	}
	t, _ := syscall.UTF16PtrFromString(title)
	s, _ := syscall.UTF16PtrFromString(text)
	procBox.Call(0, uintptr(unsafe.Pointer(s)), uintptr(unsafe.Pointer(t)), flags)
}

// desktop is where the user really sees it, also when OneDrive has moved it.
func desktop() string {
	const desktopFolder = 0x10
	buf := make([]uint16, 1024)
	if r, _, _ := procFolder.Call(0, desktopFolder, 0, 0, uintptr(unsafe.Pointer(&buf[0]))); r == 0 {
		return syscall.UTF16ToString(buf)
	}
	return filepath.Join(os.Getenv("USERPROFILE"), "Desktop")
}

// showFile opens the folder with the file selected.
func showFile(path string) {
	cmd := exec.Command("explorer.exe")
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `explorer.exe /select,"` + path + `"`}
	if cmd.Start() == nil {
		cmd.Process.Release()
	}
}

// openFile opens a file with the program Windows uses for it.
func openFile(path string) error {
	verb, _ := syscall.UTF16PtrFromString("open")
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	const showNormal = 1
	if r, _, err := procRun.Call(0, uintptr(unsafe.Pointer(verb)), uintptr(unsafe.Pointer(p)), 0, 0, showNormal); r <= 32 {
		return fmt.Errorf("couldn't open the trends page: %v", err)
	}
	return nil
}

func schtasks(args ...string) error {
	cmd := exec.Command("schtasks.exe", args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("Windows Task Scheduler: %v %s", err, bytes.TrimSpace(out))
	}
	return nil
}

func taskXML(exe string, now time.Time) string {
	var path bytes.Buffer
	xml.EscapeText(&path, []byte(exe))
	// starts a few minutes from now, then hourly; runs on battery too and catches up after sleep
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <RegistrationInfo><Description>Downloads WoW Forever auction prices for the FlipWheel addon once an hour.</Description></RegistrationInfo>
  <Triggers><TimeTrigger><Repetition><Interval>PT1H</Interval></Repetition><StartBoundary>%s</StartBoundary><Enabled>true</Enabled></TimeTrigger></Triggers>
  <Principals><Principal id="Author"><LogonType>InteractiveToken</LogonType><RunLevel>LeastPrivilege</RunLevel></Principal></Principals>
  <Settings>
    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>
    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>
    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>
    <StartWhenAvailable>true</StartWhenAvailable>
    <RunOnlyIfNetworkAvailable>true</RunOnlyIfNetworkAvailable>
    <ExecutionTimeLimit>PT15M</ExecutionTimeLimit>
    <Enabled>true</Enabled>
  </Settings>
  <Actions Context="Author"><Exec><Command>%s</Command><Arguments>update</Arguments></Exec></Actions>
</Task>`, now.Add(time.Hour).Format("2006-01-02T15:04:05"), path.String())
}

func installTask() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	var b bytes.Buffer
	b.Write([]byte{0xFF, 0xFE})
	binary.Write(&b, binary.LittleEndian, utf16.Encode([]rune(taskXML(exe, time.Now()))))
	path := filepath.Join(home(), "task.xml")
	if err := writeFile(path, b.Bytes()); err != nil {
		return err
	}
	defer os.Remove(path)
	return schtasks("/Create", "/F", "/TN", taskName, "/XML", path)
}

func removeTask() error { return schtasks("/Delete", "/F", "/TN", taskName) }
