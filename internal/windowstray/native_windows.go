package windowstray

import (
	"context"
	"errors"
	"fmt"
	"log"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

const (
	wmClose           = 0x10
	wmQueryEndSession = 0x11
	wmEndSession      = 0x16
	wmTray            = 0x8001
	wmUpdate          = 0x8002
	commandOpen       = 1
	commandLogin      = 2
	commandSettings   = 3
	commandLog        = 4
	commandQuit       = 5
)

var windows struct {
	sync.Once
	err      error
	dlls     map[string]*syscall.DLL
	callback uintptr
}
var instances sync.Map // HWND -> *application, UI state stays on its owning thread

func load() error {
	windows.Do(func() {
		kernel := syscall.NewLazyDLL("kernel32.dll")
		var directory [32768]uint16
		n, _, err := kernel.NewProc("GetSystemDirectoryW").Call(uintptr(unsafe.Pointer(&directory[0])), uintptr(len(directory)))
		if n == 0 || n >= uintptr(len(directory)) {
			windows.err = callError("GetSystemDirectoryW", err)
			return
		}
		windows.dlls = make(map[string]*syscall.DLL)
		for _, name := range []string{"kernel32.dll", "user32.dll", "shell32.dll", "advapi32.dll"} {
			dll, err := syscall.LoadDLL(filepath.Join(syscall.UTF16ToString(directory[:n]), name))
			if err != nil {
				windows.err = err
				return
			}
			windows.dlls[name] = dll
		}
		windows.callback = syscall.NewCallback(windowProcedure)
	})
	return windows.err
}
func proc(dll, name string) *syscall.Proc { return windows.dlls[dll].MustFindProc(name) }
func callError(operation string, err error) error {
	if err == nil || errors.Is(err, syscall.Errno(0)) {
		return fmt.Errorf("%s failed", operation)
	}
	return fmt.Errorf("%s: %w", operation, err)
}
func text(s string) *uint16 { return syscall.StringToUTF16Ptr(s) }

// Open uses the registered handler, without a shell command or a console child.
func Open(target string) error {
	if err := load(); err != nil {
		return err
	}
	value, err := syscall.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	result, _, _ := proc("shell32.dll", "ShellExecuteW").Call(0, uintptr(unsafe.Pointer(text("open"))), uintptr(unsafe.Pointer(value)), 0, 0, 1)
	if result <= 32 {
		return fmt.Errorf("Cannot open %s (ShellExecuteW: %d)", target, result)
	}
	return nil
}
func ShowError(err error) {
	if load() != nil {
		return
	}
	proc("user32.dll", "MessageBoxW").Call(0, uintptr(unsafe.Pointer(text(err.Error()))), uintptr(unsafe.Pointer(text("AnyKVM cannot run"))), 0x10)
}

type application struct {
	ctx     context.Context
	cancel  context.CancelFunc
	options Options
	*session
	window, icon, taskbarCreated uintptr
	notify                       notifyIcon
	err                          error
	menuOpen                     bool
}

// Run owns one hidden top-level window and a blocking native message loop.
// The worker must finish releasing controller resources before the tray exits.
func Run(ctx context.Context, cancel context.CancelFunc, options Options, run func(func(string)) error) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := load(); err != nil {
		return err
	}
	m := &application{ctx: ctx, cancel: cancel, options: options, session: newSession()}
	module, _, err := proc("kernel32.dll", "GetModuleHandleW").Call(0)
	if module == 0 {
		return callError("GetModuleHandleW", err)
	}
	className := text("AnyKVMTrayV1")
	class := windowClass{procedure: windows.callback, instance: module, className: className}
	class.size = uint32(unsafe.Sizeof(class))
	atom, _, err := proc("user32.dll", "RegisterClassExW").Call(uintptr(unsafe.Pointer(&class)))
	if atom == 0 {
		return callError("RegisterClassExW", err)
	}
	defer proc("user32.dll", "UnregisterClassW").Call(uintptr(unsafe.Pointer(className)), module)
	// No WS_VISIBLE: no taskbar button, no flash of an application window.
	m.window, _, err = proc("user32.dll", "CreateWindowExW").Call(0x80, uintptr(unsafe.Pointer(className)), uintptr(unsafe.Pointer(text("AnyKVM"))), 0x80000000, 0, 0, 0, 0, 0, 0, module, 0)
	if m.window == 0 {
		return callError("CreateWindowExW", err)
	}
	instances.Store(m.window, m)
	defer instances.Delete(m.window)
	defer proc("user32.dll", "DestroyWindow").Call(m.window)
	m.taskbarCreated, _, err = proc("user32.dll", "RegisterWindowMessageW").Call(uintptr(unsafe.Pointer(text("TaskbarCreated"))))
	if m.taskbarCreated == 0 {
		return callError("RegisterWindowMessageW", err)
	}
	m.icon, err = newDisplayIcon()
	if err != nil {
		return err
	}
	defer func() { proc("user32.dll", "DestroyIcon").Call(m.icon) }()
	m.notify = notifyIcon{window: m.window, id: 1, flags: 0x87, callback: wmTray, icon: m.icon} // MESSAGE | ICON | TIP | SHOWTIP
	m.notify.size = uint32(unsafe.Sizeof(m.notify))
	copy(m.notify.tip[:], syscall.StringToUTF16("AnyKVM"))
	if err := m.addIcon(); err != nil {
		return err
	}
	defer proc("shell32.dll", "Shell_NotifyIconW").Call(2, uintptr(unsafe.Pointer(&m.notify))) // NIM_DELETE
	// Explorer creates a private console for a console-subsystem executable.
	// Hide only that console; leave a caller's terminal visible.
	var consolePIDs [2]uint32
	count, _, _ := proc("kernel32.dll", "GetConsoleProcessList").Call(uintptr(unsafe.Pointer(&consolePIDs[0])), 2)
	if count == 1 {
		console, _, _ := proc("kernel32.dll", "GetConsoleWindow").Call()
		if console != 0 {
			proc("user32.dll", "ShowWindow").Call(console, 0)
		}
	}
	m.start(run, func() { m.post(wmUpdate) })
	defer func() { m.beginQuit(); <-m.done }()
	monitorDone := make(chan struct{})
	go func() {
		defer close(monitorDone)
		select {
		case <-ctx.Done():
			m.post(wmClose)
		case <-m.done:
		}
	}()
	defer func() { cancel(); <-monitorDone }()
	var msg message
	for {
		result, _, err := proc("user32.dll", "GetMessageW").Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(result) == -1 {
			return callError("GetMessageW", err)
		}
		if result == 0 {
			return m.err
		}
		proc("user32.dll", "TranslateMessage").Call(uintptr(unsafe.Pointer(&msg)))
		proc("user32.dll", "DispatchMessageW").Call(uintptr(unsafe.Pointer(&msg)))
	}
}

func (m *application) post(id uintptr) { proc("user32.dll", "PostMessageW").Call(m.window, id, 0, 0) }
func (m *application) addIcon() error {
	ok, _, err := proc("shell32.dll", "Shell_NotifyIconW").Call(0, uintptr(unsafe.Pointer(&m.notify)))
	if ok == 0 {
		return callError("Shell_NotifyIconW(NIM_ADD)", err)
	}
	m.notify.version = 4
	ok, _, err = proc("shell32.dll", "Shell_NotifyIconW").Call(4, uintptr(unsafe.Pointer(&m.notify)))
	if ok == 0 {
		proc("shell32.dll", "Shell_NotifyIconW").Call(2, uintptr(unsafe.Pointer(&m.notify)))
		return callError("Shell_NotifyIconW(NIM_SETVERSION)", err)
	}
	return nil
}
func windowProcedure(window uintptr, id uint32, wp, lp uintptr) uintptr {
	value, ok := instances.Load(window)
	if !ok {
		result, _, _ := proc("user32.dll", "DefWindowProcW").Call(window, uintptr(id), wp, lp)
		return result
	}
	m := value.(*application)
	switch uintptr(id) {
	case m.taskbarCreated:
		if err := m.addIcon(); err != nil {
			m.fail(err)
			m.beginQuit()
		}
		return 0
	case wmTray:
		switch uint16(lp) {
		case 0x7b, 0x400, 0x401:
			m.showMenu() // WM_CONTEXTMENU, NIN_SELECT, NIN_KEYSELECT
		}
		return 0
	case 0x1a, 0x31a, 0x2e0: // WM_SETTINGCHANGE, WM_THEMECHANGED, WM_DPICHANGED
		m.refreshIcon()
	case wmUpdate:
		m.updates()
		return 0
	case wmClose:
		m.beginQuit()
		return 0
	case wmQueryEndSession:
		return 1
	case wmEndSession:
		if wp != 0 {
			m.beginQuit()
			select {
			case <-m.done:
			case <-time.After(4 * time.Second):
			}
		}
		return 0
	}
	result, _, _ := proc("user32.dll", "DefWindowProcW").Call(window, uintptr(id), wp, lp)
	return result
}
func (m *application) beginQuit()     { m.launch.quit(); m.cancel() }
func (m *application) fail(err error) { log.Print(err); ShowError(err) }
func (m *application) open(target string) {
	if err := Open(target); err != nil {
		m.fail(err)
	}
}
func (m *application) updates() {
	select {
	case url := <-m.ready:
		m.launch.ready(url)
	default:
	}
	select {
	case err := <-m.result:
		if err != nil && !errors.Is(err, context.Canceled) {
			m.err = err
		}
		m.beginQuit()
		proc("user32.dll", "PostQuitMessage").Call(0)
	default:
	}
}
func (m *application) showMenu() {
	if m.menuOpen {
		return
	}
	m.menuOpen = true
	defer func() { m.menuOpen = false }()
	menu, _, err := proc("user32.dll", "CreatePopupMenu").Call()
	if menu == 0 {
		m.fail(callError("CreatePopupMenu", err))
		return
	}
	defer proc("user32.dll", "DestroyMenu").Call(menu)
	appendItem := func(id uintptr, title string, flags uintptr) {
		proc("user32.dll", "AppendMenuW").Call(menu, flags, id, uintptr(unsafe.Pointer(text(title))))
	}
	disabled := func(value bool) uintptr {
		if value {
			return 1
		}
		return 0
	}
	registered, loginErr := LoginRegistered()
	loginFlags := disabled(m.launch.closing || loginErr != nil || m.options.LoginCommand == "")
	if registered {
		loginFlags |= 8
	}
	title := "Start at login"
	if loginErr != nil || m.options.LoginCommand == "" {
		title += " (unavailable)"
	}
	appendItem(commandLogin, title, loginFlags)
	appendItem(commandSettings, "Startup settings...", 0)
	appendItem(0, "", 0x800)
	appendItem(commandLog, "Open log", 0)
	appendItem(0, "", 0x800)
	appendItem(commandOpen, "&Settings", disabled(!m.launch.canOpen()))
	quitTitle := "Quit"
	if m.launch.closing {
		quitTitle = "Quitting..."
	}
	appendItem(commandQuit, quitTitle, disabled(m.launch.closing))
	var position point
	proc("user32.dll", "GetCursorPos").Call(uintptr(unsafe.Pointer(&position)))
	proc("user32.dll", "SetForegroundWindow").Call(m.window)
	selected, _, _ := proc("user32.dll", "TrackPopupMenu").Call(menu, 0x102, uintptr(int64(position.x)), uintptr(int64(position.y)), 0, m.window, 0)
	m.post(0) // Required to dismiss subsequent notification-area menus correctly.
	if m.launch.closing {
		return
	}
	switch selected {
	case commandOpen:
		if m.launch.canOpen() {
			m.open(m.launch.url)
		}
	case commandLogin:
		// Re-read the system entry at the click, never silently re-register it.
		registered, err := LoginRegistered()
		if err == nil {
			err = SetLogin(!registered, m.options.LoginCommand)
		}
		if err != nil {
			m.fail(err)
		}
	case commandSettings:
		m.open("ms-settings:startupapps")
	case commandLog:
		m.open(m.options.LogPath)
	case commandQuit:
		m.beginQuit()
	}
}
