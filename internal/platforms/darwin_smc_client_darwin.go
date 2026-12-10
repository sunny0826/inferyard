//go:build darwin

package platforms

import (
	"encoding/binary"
	"errors"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
)

const (
	smcExpectedKeyDataSize = 80
	smcMaxKeyCount         = 4096
)

type smcVersion struct {
	Major    uint8
	Minor    uint8
	Build    uint8
	Reserved uint8
	Release  uint16
}

type smcLimits struct {
	Version uint16
	Length  uint16
	CPU     uint32
	GPU     uint32
	Memory  uint32
}

type smcKeyInfo struct {
	Size       uint32
	Kind       uint32
	Attributes uint8
}

type smcKeyData struct {
	Key     uint32
	Version smcVersion
	Limits  smcLimits
	Info    smcKeyInfo
	Result  uint8
	Status  uint8
	Command uint8
	Index   uint32
	Data    [32]byte
}

type darwinSMCFuncs struct {
	ioServiceMatching         func(name string) uintptr
	ioServiceGetMatchingSvc   func(mainPort uint32, matching uintptr) uint32
	ioServiceOpen             func(service uint32, owningTask uint32, connType uint32, conn *uint32) int32
	ioServiceClose            func(conn uint32) int32
	ioObjectRelease           func(obj uint32) int32
	ioRegEntryGetRegistryID   func(entry uint32, entryID *uint64) int32
	ioConnectCallStructMethod func(conn uint32, sel uint32, in unsafe.Pointer, inSize uintptr, out unsafe.Pointer, outSize *uintptr) int32
	taskSelfTrap              func() uint32
}

var loadDarwinSMC = sync.OnceValues(func() (darwinSMCFuncs, error) {
	ioH, err := purego.Dlopen("/System/Library/Frameworks/IOKit.framework/IOKit", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return darwinSMCFuncs{}, err
	}
	sysH, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return darwinSMCFuncs{}, err
	}
	var fn darwinSMCFuncs
	purego.RegisterLibFunc(&fn.ioServiceMatching, ioH, "IOServiceMatching")
	purego.RegisterLibFunc(&fn.ioServiceGetMatchingSvc, ioH, "IOServiceGetMatchingService")
	purego.RegisterLibFunc(&fn.ioServiceOpen, ioH, "IOServiceOpen")
	purego.RegisterLibFunc(&fn.ioServiceClose, ioH, "IOServiceClose")
	purego.RegisterLibFunc(&fn.ioObjectRelease, ioH, "IOObjectRelease")
	purego.RegisterLibFunc(&fn.ioRegEntryGetRegistryID, ioH, "IORegistryEntryGetRegistryEntryID")
	purego.RegisterLibFunc(&fn.ioConnectCallStructMethod, ioH, "IOConnectCallStructMethod")
	purego.RegisterLibFunc(&fn.taskSelfTrap, sysH, "task_self_trap")
	return fn, nil
})

type smcKeyMeta struct {
	size       uint32
	kind       string
	attributes uint8
}

type smcClient struct {
	fn        darwinSMCFuncs
	service   uint32
	conn      uint32
	entryID   uint64
	infoCache map[string]smcKeyMeta
	closed    bool
}

func openSMCClient() (*smcClient, error) {
	if unsafe.Sizeof(smcKeyData{}) != smcExpectedKeyDataSize {
		return nil, errors.New("smc_native_abi_unavailable")
	}
	fn, err := loadDarwinSMC()
	if err != nil {
		return nil, errors.New("smc_native_abi_unavailable")
	}
	svc := fn.ioServiceGetMatchingSvc(0, fn.ioServiceMatching("AppleSMC"))
	if svc == 0 {
		return nil, errors.New("smc_service_unavailable")
	}
	var conn uint32
	if fn.ioServiceOpen(svc, fn.taskSelfTrap(), 0, &conn) != 0 || conn == 0 {
		fn.ioObjectRelease(svc)
		return nil, errors.New("smc_connection_unavailable")
	}
	c := &smcClient{
		fn:        fn,
		service:   svc,
		conn:      conn,
		infoCache: map[string]smcKeyMeta{},
	}
	id, err := c.identity()
	if err != nil {
		c.close()
		return nil, err
	}
	c.entryID = id
	return c, nil
}

func (c *smcClient) close() {
	if c == nil || c.closed {
		return
	}
	c.closed = true
	if c.conn != 0 {
		c.fn.ioServiceClose(c.conn)
	}
	if c.service != 0 {
		c.fn.ioObjectRelease(c.service)
	}
}

func (c *smcClient) identity() (uint64, error) {
	var id uint64
	if c.fn.ioRegEntryGetRegistryID(c.service, &id) != 0 || id == 0 {
		return 0, errors.New("smc_identity_unavailable")
	}
	return id, nil
}

func (c *smcClient) rpcUnchecked(req smcKeyData) (smcKeyData, error) {
	var resp smcKeyData
	size := unsafe.Sizeof(resp)
	code := c.fn.ioConnectCallStructMethod(c.conn, 2, unsafe.Pointer(&req), unsafe.Sizeof(req), unsafe.Pointer(&resp), &size)
	if code != 0 || resp.Result != 0 || size != unsafe.Sizeof(resp) {
		return smcKeyData{}, errors.New("smc_read_unavailable")
	}
	return resp, nil
}

func smcEncodeKey(key string) (uint32, error) {
	if len(key) != 4 {
		return 0, errors.New("invalid_smc_key")
	}
	for i := 0; i < 4; i++ {
		if key[i] >= 0x80 {
			return 0, errors.New("invalid_smc_key")
		}
	}
	return binary.BigEndian.Uint32([]byte(key)), nil
}

func smcDecodeKey(v uint32) string {
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], v)
	return string(b[:])
}

func (c *smcClient) infoUnchecked(key string) (smcKeyMeta, error) {
	if cached, ok := c.infoCache[key]; ok {
		return cached, nil
	}
	k, err := smcEncodeKey(key)
	if err != nil {
		return smcKeyMeta{}, err
	}
	resp, err := c.rpcUnchecked(smcKeyData{Key: k, Command: 9})
	if err != nil {
		return smcKeyMeta{}, err
	}
	meta := smcKeyMeta{
		size:       resp.Info.Size,
		kind:       smcDecodeKey(resp.Info.Kind),
		attributes: resp.Info.Attributes,
	}
	c.infoCache[key] = meta
	return meta, nil
}

func (c *smcClient) readUnchecked(key string) (smcKeyMeta, []byte, error) {
	meta, err := c.infoUnchecked(key)
	if err != nil {
		return smcKeyMeta{}, nil, err
	}
	if meta.size == 0 || meta.size > 32 {
		return smcKeyMeta{}, nil, errors.New("invalid_smc_payload_size")
	}
	k, err := smcEncodeKey(key)
	if err != nil {
		return smcKeyMeta{}, nil, err
	}
	t, err := smcEncodeKey(meta.kind)
	if err != nil {
		return smcKeyMeta{}, nil, err
	}
	req := smcKeyData{
		Key:     k,
		Command: 5,
		Info:    smcKeyInfo{Size: meta.size, Kind: t, Attributes: meta.attributes},
	}
	resp, err := c.rpcUnchecked(req)
	if err != nil {
		return smcKeyMeta{}, nil, err
	}
	return meta, append([]byte(nil), resp.Data[:meta.size]...), nil
}

func (c *smcClient) keys(limit int) ([]string, error) {
	if id, err := c.identity(); err != nil || id != c.entryID {
		return nil, errors.New("source_changed")
	}
	meta, raw, err := c.readUnchecked("#KEY")
	if err != nil {
		return nil, err
	}
	if meta.size != 4 || meta.kind != "ui32" {
		return nil, errors.New("smc_key_inventory_invalid")
	}
	count := int(binary.BigEndian.Uint32(raw))
	if count <= 0 || count > limit {
		return nil, errors.New("smc_key_inventory_limit")
	}
	keys := make([]string, 0, count)
	seen := make(map[string]bool, count)
	for i := 0; i < count; i++ {
		resp, err := c.rpcUnchecked(smcKeyData{Command: 8, Index: uint32(i)})
		if err != nil {
			return nil, err
		}
		k := smcDecodeKey(resp.Key)
		if seen[k] {
			return nil, errors.New("smc_key_inventory_duplicate")
		}
		seen[k] = true
		keys = append(keys, k)
	}
	if id, err := c.identity(); err != nil || id != c.entryID {
		return nil, errors.New("source_changed")
	}
	return keys, nil
}
