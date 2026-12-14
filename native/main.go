package main

/*
#include "native.h"
*/
import "C"

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"unsafe"
)

type runtime struct {
	host           *C.cpa_host
	ctx            context.Context
	cancel         context.CancelFunc
	active         sync.WaitGroup
	mu             sync.Mutex
	logins         map[string]*login
	bridges        map[string]bool
	identityOrigin string
}

var lifecycle struct {
	sync.Mutex
	current *runtime
}

const maxRPCSize = 64 << 20

//export cliproxy_plugin_init
func cliproxy_plugin_init(host *C.cpa_host, out *C.cpa_plugin) C.int {
	if host == nil || host.abi_version != 1 || out == nil {
		return -1
	}
	lifecycle.Lock()
	defer lifecycle.Unlock()
	if lifecycle.current != nil {
		return -1
	}
	ctx, cancel := context.WithCancel(context.Background())
	lifecycle.current = &runtime{host: host, ctx: ctx, cancel: cancel}
	C.initialize(out)
	return 0
}

//export pluginCall
func pluginCall(method *C.char, request *C.uint8_t, size C.size_t, out *C.cpa_buffer) C.int {
	if method == nil || out == nil || size > maxRPCSize || (size != 0 && request == nil) {
		return -1
	}
	out.ptr, out.len = nil, 0
	name := C.GoString(method)
	result, err := dispatch(name, C.GoBytes(unsafe.Pointer(request), C.int(size)))
	env := envelope{OK: err == nil, Result: result}
	if err != nil {
		env.Error = &rpcError{Code: "plugin_error", Message: err.Error(), HTTPStatus: 500}
		if typed := new(rpcError); errors.As(err, &typed) {
			env.Error = typed
		}
	}
	data, err := json.Marshal(env)
	if err != nil {
		return -1
	}
	out.ptr, out.len = C.CBytes(data), C.size_t(len(data))
	return 0
}

func dispatch(name string, raw []byte) (any, error) {
	lifecycle.Lock()
	r := lifecycle.current
	if r == nil {
		lifecycle.Unlock()
		return nil, errors.New("Phanthy plugin is stopped")
	}
	if name == "plugin.quiesce" || name == "plugin.shutdown" {
		r.cancel()
		r.active.Wait()
		r.logins, r.bridges = nil, nil
		lifecycle.Unlock()
		return struct{}{}, nil
	}
	if name == "plugin.register" || name == "plugin.reconfigure" {
		if r.ctx.Err() != nil {
			r.ctx, r.cancel = context.WithCancel(context.Background())
		}
		lifecycle.Unlock()
		return registration(), nil
	}
	if r.ctx.Err() != nil {
		lifecycle.Unlock()
		return nil, &rpcError{Code: "unavailable", Message: "Phanthy plugin is quiesced", HTTPStatus: 503}
	}
	r.active.Add(1)
	lifecycle.Unlock()
	defer r.active.Done()
	return handle(r, name, raw)
}

//export pluginFree
func pluginFree(ptr unsafe.Pointer, _ C.size_t) {
	C.free(ptr)
}

//export pluginShutdown
func pluginShutdown() {
	lifecycle.Lock()
	defer lifecycle.Unlock()
	if r := lifecycle.current; r != nil {
		r.cancel()
		r.active.Wait()
		lifecycle.current = nil
	}
}

func (r *runtime) callHost(method string, params any, output any) error {
	data, err := json.Marshal(params)
	if err != nil {
		return err
	}
	cName := C.CString(method)
	defer C.free(unsafe.Pointer(cName))
	var out C.cpa_buffer
	defer C.release(r.host, &out)
	if C.invoke(r.host, cName, (*C.uint8_t)(unsafe.Pointer(&data[0])), C.size_t(len(data)), &out) != 0 {
		return errors.New("CPA host callback failed")
	}
	if out.ptr == nil || out.len > maxRPCSize {
		return errors.New("invalid CPA host response")
	}
	var reply struct {
		OK     bool            `json:"ok"`
		Result json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal(C.GoBytes(out.ptr, C.int(out.len)), &reply); err != nil || !reply.OK {
		return errors.New("CPA host rejected the callback")
	}
	if output == nil {
		return nil
	}
	return json.Unmarshal(reply.Result, output)
}

func main() {}
