package sandbox

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// An AppContainer is how Windows holds the programs of its store: what they
// open must name them. Cairn makes a new one for each program it starts, so
// that two programs of one extension, each for another customer, are strangers
// too, and gives it no capability of Windows: no network, this machine
// included. It is let into its own folder by a capability that only Cairn
// knows of, derived from the path of the folder: nothing has to be taken back
// from the folder when the container goes.

var (
	userenv                 = windows.NewLazySystemDLL("userenv.dll")
	createAppContainer      = userenv.NewProc("CreateAppContainerProfile")
	deleteAppContainer      = userenv.NewProc("DeleteAppContainerProfile")
	appContainerFolder      = userenv.NewProc("GetAppContainerFolderPath")
	containerPrefix         = "cairn.extension."
	containerMappings       = `Software\Classes\Local Settings\Software\Microsoft\Windows\CurrentVersion\AppContainer\Mappings`
	allApplicationPackages  = "S-1-15-2-1"
	interpreterCapability   = "cairn interpreter"
	attributeSecurityLimits = uintptr(0x00020009) // PROC_THREAD_ATTRIBUTE_SECURITY_CAPABILITIES
)

type container struct {
	name string
	sid  *windows.SID
}

func hresult(what string, r uintptr) error {
	if int32(r) >= 0 {
		return nil
	}
	if r&0xffff0000 == 0x80070000 { // a Win32 error
		return fmt.Errorf("%s: %w", what, syscall.Errno(r&0xffff))
	}
	return fmt.Errorf("%s: 0x%x", what, uint32(r))
}

func newContainer() (*container, error) {
	id := make([]byte, 12)
	if _, err := rand.Read(id); err != nil {
		return nil, err
	}
	c := &container{name: containerPrefix + strconv.Itoa(os.Getpid()) + "." + hex.EncodeToString(id)}
	name, err := windows.UTF16PtrFromString(c.name)
	if err != nil {
		return nil, err
	}
	var sid *windows.SID
	r, _, _ := createAppContainer.Call(uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(name)), 0, 0, uintptr(unsafe.Pointer(&sid)))
	if err := hresult("AppContainer", r); err != nil {
		return nil, err
	}
	c.sid, err = sid.Copy()
	windows.FreeSid(sid)
	if err == nil {
		err = c.withoutFolder()
	}
	if err != nil {
		c.remove()
		return nil, err
	}
	return c, nil
}

// withoutFolder removes the folder Windows makes for the container, the only
// place where it could write.
func (c *container) withoutFolder() error {
	sid, err := windows.UTF16PtrFromString(c.sid.String())
	if err != nil {
		return err
	}
	var path *uint16
	r, _, _ := appContainerFolder.Call(uintptr(unsafe.Pointer(sid)), uintptr(unsafe.Pointer(&path)))
	if err := hresult("AppContainer", r); err != nil {
		return err
	}
	defer windows.CoTaskMemFree(unsafe.Pointer(path))
	for dir := windows.UTF16PtrToString(path); ; dir = filepath.Dir(dir) {
		if strings.EqualFold(filepath.Base(dir), c.name) {
			return os.RemoveAll(dir)
		}
		if dir == filepath.Dir(dir) {
			return errors.New("AppContainer: dossier inattendu")
		}
	}
}

func (c *container) remove() { removeContainer(c.name) }

func removeContainer(name string) {
	if p, err := windows.UTF16PtrFromString(name); err == nil {
		deleteAppContainer.Call(uintptr(unsafe.Pointer(p)))
	}
}

// removeLeftContainers removes those of a Cairn that was cut.
func removeLeftContainers() {
	k, err := registry.OpenKey(registry.CURRENT_USER, containerMappings, registry.ENUMERATE_SUB_KEYS)
	if err != nil {
		return
	}
	defer k.Close()
	sids, _ := k.ReadSubKeyNames(-1)
	for _, sid := range sids {
		sub, err := registry.OpenKey(k, sid, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		name, _, err := sub.GetStringValue("Moniker")
		sub.Close()
		rest, ours := strings.CutPrefix(name, containerPrefix)
		if err != nil || !ours {
			continue
		}
		pid, err := strconv.ParseUint(strings.SplitN(rest, ".", 2)[0], 10, 32)
		if err != nil {
			continue
		}
		h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
		if err == nil {
			windows.CloseHandle(h)
		} else if errors.Is(err, windows.ERROR_INVALID_PARAMETER) { // no such process
			removeContainer(name)
		}
	}
}

// canContain is asked once: the service that keeps containers off the network
// runs, and this account may make one.
var canContain = sync.OnceValue(func() error {
	if err := firewallRuns(); err != nil {
		return err
	}
	removeLeftContainers()
	c, err := newContainer()
	if err != nil {
		return err
	}
	c.remove()
	return nil
})

func firewallRuns() error {
	m, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return fmt.Errorf("services: %w", err)
	}
	defer windows.CloseServiceHandle(m)
	name, _ := windows.UTF16PtrFromString("mpssvc")
	s, err := windows.OpenService(m, name, windows.SERVICE_QUERY_STATUS)
	if err != nil {
		return fmt.Errorf("pare-feu Windows : %w", err)
	}
	defer windows.CloseServiceHandle(s)
	var st windows.SERVICE_STATUS
	if err := windows.QueryServiceStatus(s, &st); err != nil {
		return fmt.Errorf("pare-feu Windows : %w", err)
	}
	if st.CurrentState != windows.SERVICE_RUNNING {
		return errors.New("le service du pare-feu Windows est arrêté, et c'est lui qui coupe le réseau")
	}
	return nil
}

// capability is a right with a name, which Windows itself gives to nobody.
func capability(name string) (*windows.SID, error) {
	sum := sha256.Sum256([]byte("cairn:" + strings.ToLower(name)))
	s := "S-1-15-3-1024"
	for i := 0; i < len(sum); i += 4 {
		s += "-" + strconv.FormatUint(uint64(binary.LittleEndian.Uint32(sum[i:])), 10)
	}
	return windows.StringToSid(s)
}

// letRead lets a capability read and run what is in a folder, besides those
// who already could.
func letRead(dir string, to *windows.SID) error {
	sd, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	old, _, err := sd.DACL()
	if err != nil {
		return err
	}
	acl, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{{AccessPermissions: windows.GENERIC_READ | windows.GENERIC_EXECUTE, AccessMode: windows.GRANT_ACCESS,
		Inheritance: windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT,
		Trustee:     windows.TRUSTEE{TrusteeForm: windows.TRUSTEE_IS_SID, TrusteeType: windows.TRUSTEE_IS_UNKNOWN, TrusteeValue: windows.TrusteeValueFromSID(to)}}}, old)
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION, nil, nil, acl, nil)
}

// named says whether the access list of a folder names one of these.
func named(dir string, sids ...string) bool {
	sd, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return false
	}
	for _, sid := range sids {
		if strings.Contains(sd.String(), ";"+sid+")") {
			return true
		}
	}
	return false
}

// openInterpreter: one installed for everybody is open to containers already;
// one installed for this account only is opened, once. That takes many
// seconds, for its thousands of files: one at a time, and before the start.
func openInterpreter(dir string) (*windows.SID, error) {
	opening.Lock()
	defer opening.Unlock()
	c, err := capability(interpreterCapability)
	if err != nil {
		return nil, err
	}
	if named(dir, "AC", allApplicationPackages, c.String()) {
		return c, nil
	}
	if err := letRead(dir, c); err != nil {
		return nil, fmt.Errorf("l'extension ne peut pas lire %s (%w) : installe ce programme pour tous les utilisateurs, dans « Program Files »", dir, err)
	}
	return c, nil
}

var opening sync.Mutex

type securityCapabilities struct { // SECURITY_CAPABILITIES
	container *windows.SID
	list      *windows.SIDAndAttributes
	count     uint32
	_         uint32
}

// start starts p.cmd in the container, suspended.
func (c *container) start(p *Process, s Spec) error {
	own, err := capability(s.Dir)
	if err != nil {
		return err
	}
	if err := letRead(s.Dir, own); err != nil {
		return fmt.Errorf("droits du dossier de l'extension : %w", err)
	}
	caps := []windows.SIDAndAttributes{{Sid: own, Attributes: windows.SE_GROUP_ENABLED}}
	for _, dir := range s.ReadPaths {
		in, err := openInterpreter(dir)
		if err != nil {
			return err
		}
		caps = append(caps, windows.SIDAndAttributes{Sid: in, Attributes: windows.SE_GROUP_ENABLED})
	}
	limits := &securityCapabilities{container: c.sid, list: &caps[0], count: uint32(len(caps))}

	// Another program of the same extension could otherwise open this one.
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;GA;;;" + user.User.Sid.String() + ")(A;;GA;;;SY)")
	if err != nil {
		return err
	}
	sa := &windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(*sa))

	path, err := windows.UTF16PtrFromString(s.Path)
	if err != nil {
		return err
	}
	line, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(append([]string{s.Path}, s.Args...)))
	if err != nil {
		return err
	}
	dir, err := windows.UTF16PtrFromString(s.Dir)
	if err != nil {
		return err
	}
	var env []uint16
	// Windows replaces them by folders of the container, and refuses to start
	// a program that has none.
	for _, k := range []string{"LOCALAPPDATA", "TEMP", "TMP"} {
		p.cmd.Env = append(p.cmd.Env, k+"="+s.Dir)
	}
	for _, e := range p.cmd.Env {
		if strings.IndexByte(e, 0) >= 0 {
			return errors.New("variable d'environnement invalide")
		}
		env = append(append(env, utf16.Encode([]rune(e))...), 0)
	}
	env = append(env, 0)

	var streams [3]windows.Handle
	self := windows.CurrentProcess()
	defer func() {
		for _, h := range streams {
			if h != 0 {
				windows.CloseHandle(h)
			}
		}
	}()
	// No other program started meanwhile may inherit the streams.
	syscall.ForkLock.Lock()
	defer syscall.ForkLock.Unlock()
	for i, f := range []any{p.cmd.Stdin, p.cmd.Stdout, p.cmd.Stderr} {
		if err := windows.DuplicateHandle(self, windows.Handle(f.(*os.File).Fd()), self, &streams[i], 0, true, windows.DUPLICATE_SAME_ACCESS); err != nil {
			return err
		}
	}
	attrs, err := windows.NewProcThreadAttributeList(2)
	if err != nil {
		return err
	}
	defer attrs.Delete()
	if err := attrs.Update(attributeSecurityLimits, unsafe.Pointer(limits), unsafe.Sizeof(*limits)); err != nil {
		return err
	}
	if err := attrs.Update(windows.PROC_THREAD_ATTRIBUTE_HANDLE_LIST, unsafe.Pointer(&streams[0]), unsafe.Sizeof(streams)); err != nil {
		return err
	}
	si := &windows.StartupInfoEx{ProcThreadAttributeList: attrs.List()}
	si.Cb = uint32(unsafe.Sizeof(*si))
	si.Flags = windows.STARTF_USESTDHANDLES
	si.StdInput, si.StdOutput, si.StdErr = streams[0], streams[1], streams[2]
	var pi windows.ProcessInformation
	// Detached: the console window Cairn runs in is not theirs to read.
	err = windows.CreateProcess(path, line, sa, sa, true, windows.CREATE_SUSPENDED|windows.CREATE_NEW_PROCESS_GROUP|windows.BELOW_NORMAL_PRIORITY_CLASS|
		windows.DETACHED_PROCESS|windows.CREATE_UNICODE_ENVIRONMENT|windows.EXTENDED_STARTUPINFO_PRESENT, &env[0], dir, &si.StartupInfo, &pi)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(pi.Process)
	defer windows.CloseHandle(pi.Thread)
	if p.cmd.Process, err = os.FindProcess(int(pi.ProcessId)); err != nil {
		windows.TerminateProcess(pi.Process, 1)
	}
	return err
}

// wait is what exec.Cmd does for a program it started itself.
func wait(p *os.Process) error {
	st, err := p.Wait()
	if err == nil && !st.Success() {
		err = &exec.ExitError{ProcessState: st}
	}
	return err
}
