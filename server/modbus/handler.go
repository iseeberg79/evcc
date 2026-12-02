package modbus

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math/bits"
	"net"
	"time"

	"github.com/andig/mbserver"
	"github.com/evcc-io/evcc/util"
	"github.com/evcc-io/evcc/util/modbus"
	gridx "github.com/grid-x/modbus"
)

type handler struct {
	log      *util.Logger
	readOnly ReadOnlyMode
	conn     *modbus.Connection
}

func bytesAsUint16(b []byte) []uint16 {
	u := make([]uint16, 0, len(b)/2)
	for i := range len(b) / 2 {
		u = append(u, binary.BigEndian.Uint16(b[2*i:]))
	}
	return u
}

func asBytes(u []uint16) []byte {
	b := make([]byte, 2*len(u))
	for i, u := range u {
		binary.BigEndian.PutUint16(b[2*i:], u)
	}
	return b
}

// trackDuration logs how long a request took, split into queueing behind other requests on the shared upstream connection and time at the device
func (h *handler) trackDuration(conn *modbus.Connection, desc string) func() {
	start := time.Now()
	return func() {
		h.log.TRACE.Printf("duration %s: total %v wait %v upstream %v", desc, time.Since(start), conn.QueueWait, conn.Upstream)
	}
}

func (h *handler) logResult(op string, b []byte, err error) {
	if err == nil {
		h.log.TRACE.Printf(op+": % 0x", b)
	} else {
		h.log.TRACE.Printf(op+": %v", err)
	}
}

// mapError passes device exceptions through and reports upstream timeouts as gateway target failure (0x0B)
// instead of letting mbserver map them to server device failure (0x04)
func mapError(err error) error {
	if me, ok := errors.AsType[*gridx.Error](err); ok {
		return mbserver.MapExceptionCodeToError(me.ExceptionCode)
	}
	if ne, ok := errors.AsType[net.Error](err); ok && ne.Timeout() {
		return mbserver.ErrGWTargetFailedToRespond
	}
	return err
}

func (h *handler) exceptionToUint16AndError(op string, b []byte, err error) ([]uint16, error) {
	h.logResult(op, b, err)
	return bytesAsUint16(b), mapError(err)
}

func coilsToBytes(b []bool) []byte {
	l := len(b) / 8
	if len(b)%8 != 0 {
		l++
	}

	res := make([]byte, l)

	for i, bb := range b {
		if bb {
			byteNum := i / 8
			bit := i % 8

			res[byteNum] |= bits.RotateLeft8(1, bit)
		}
	}

	return res
}

func (h *handler) bytesToBoolResult(op string, qty uint16, b []byte, err error) ([]bool, error) {
	h.logResult(op, b, err)
	err = mapError(err)

	var res []bool

LOOP:
	for _, bb := range b {
		for bit := range 8 {
			if len(res) >= int(qty) {
				break LOOP
			}

			res = append(res, bits.RotateLeft8(bb, -bit)&1 != 0)
		}
	}

	return res, err
}

func (h *handler) HandleDiscreteInputs(req *mbserver.DiscreteInputsRequest) ([]bool, error) {
	conn := h.conn.Clone(req.UnitId)
	defer h.trackDuration(conn, fmt.Sprintf("read discrete: client %s id %d addr %d qty %d", req.ClientAddr, req.UnitId, req.Addr, req.Quantity))()
	h.log.TRACE.Printf("read discrete: client %s id %d addr %d qty %d", req.ClientAddr, req.UnitId, req.Addr, req.Quantity)
	b, err := conn.ReadDiscreteInputs(req.Addr, req.Quantity)
	return h.bytesToBoolResult("read discrete", req.Quantity, b, err)
}

func (h *handler) HandleCoils(req *mbserver.CoilsRequest) ([]bool, error) {
	conn := h.conn.Clone(req.UnitId)
	defer h.trackDuration(conn, fmt.Sprintf("coils: client %s id %d addr %d qty %d write %t", req.ClientAddr, req.UnitId, req.Addr, req.Quantity, req.IsWrite))()
	if req.IsWrite {
		switch h.readOnly {
		case ReadOnlyDeny:
			h.log.TRACE.Printf("deny: write coils: client %s id %d addr %d qty %d val %v", req.ClientAddr, req.UnitId, req.Addr, req.Quantity, req.Args)
			return nil, mbserver.ErrIllegalFunction
		case ReadOnlyTrue:
			h.log.TRACE.Printf("ignore: write coils: client %s id %d addr %d qty %d val %v", req.ClientAddr, req.UnitId, req.Addr, req.Quantity, req.Args)
			return req.Args, nil
		}

		if req.WriteFuncCode == gridx.FuncCodeWriteSingleCoil {
			h.log.TRACE.Printf("write coil: client %s id %d addr %d val %t", req.ClientAddr, req.UnitId, req.Addr, req.Args[0])
			var u uint16
			if req.Args[0] {
				u = 0xFF00
			}

			b, err := conn.WriteSingleCoil(req.Addr, u)
			return h.bytesToBoolResult("write coil", req.Quantity, b, err)
		}

		h.log.TRACE.Printf("write coils: client %s id %d addr %d qty %d val %v", req.ClientAddr, req.UnitId, req.Addr, req.Quantity, req.Args)
		args := coilsToBytes(req.Args)
		b, err := conn.WriteMultipleCoils(req.Addr, req.Quantity, args)
		return h.bytesToBoolResult("write coils", req.Quantity, b, err)
	}

	h.log.TRACE.Printf("read coils: client %s id %d addr %d qty %d", req.ClientAddr, req.UnitId, req.Addr, req.Quantity)
	b, err := conn.ReadCoils(req.Addr, req.Quantity)
	return h.bytesToBoolResult("read coils", req.Quantity, b, err)
}

func (h *handler) HandleInputRegisters(req *mbserver.InputRegistersRequest) ([]uint16, error) {
	conn := h.conn.Clone(req.UnitId)
	defer h.trackDuration(conn, fmt.Sprintf("read input: client %s id %d addr %d qty %d", req.ClientAddr, req.UnitId, req.Addr, req.Quantity))()
	h.log.TRACE.Printf("read input: client %s id %d addr %d qty %d", req.ClientAddr, req.UnitId, req.Addr, req.Quantity)
	b, err := conn.ReadInputRegisters(req.Addr, req.Quantity)
	return h.exceptionToUint16AndError("read input", b, err)
}

func (h *handler) HandleHoldingRegisters(req *mbserver.HoldingRegistersRequest) ([]uint16, error) {
	conn := h.conn.Clone(req.UnitId)
	defer h.trackDuration(conn, fmt.Sprintf("holding: client %s id %d addr %d qty %d write %t", req.ClientAddr, req.UnitId, req.Addr, req.Quantity, req.IsWrite))()
	if req.IsWrite {
		switch h.readOnly {
		case ReadOnlyDeny:
			h.log.TRACE.Printf("deny: write holdings: client %s id %d addr %d qty %d val %0x", req.ClientAddr, req.UnitId, req.Addr, req.Quantity, asBytes(req.Args))
			return nil, mbserver.ErrIllegalFunction
		case ReadOnlyTrue:
			h.log.TRACE.Printf("ignore: write holdings: client %s id %d addr %d qty %d val %0x", req.ClientAddr, req.UnitId, req.Addr, req.Quantity, asBytes(req.Args))
			return req.Args, nil
		}

		if req.WriteFuncCode == gridx.FuncCodeWriteSingleRegister {
			h.log.TRACE.Printf("write holding: client %s id %d addr %d val %04x", req.ClientAddr, req.UnitId, req.Addr, req.Args[0])
			b, err := conn.WriteSingleRegister(req.Addr, req.Args[0])
			return h.exceptionToUint16AndError("write holding", b, err)
		}

		h.log.TRACE.Printf("write holdings: client %s id %d addr %d qty %d val %0x", req.ClientAddr, req.UnitId, req.Addr, req.Quantity, asBytes(req.Args))
		b, err := conn.WriteMultipleRegisters(req.Addr, req.Quantity, asBytes(req.Args))
		return h.exceptionToUint16AndError("write multiple holding", b, err)
	}

	h.log.TRACE.Printf("read holdings: client %s id %d addr %d qty %d", req.ClientAddr, req.UnitId, req.Addr, req.Quantity)
	b, err := conn.ReadHoldingRegisters(req.Addr, req.Quantity)
	return h.exceptionToUint16AndError("read holding", b, err)
}

var _ mbserver.RawRequestHandler = (*handler)(nil)

// HandleRaw forwards function codes not handled by mbserver
func (h *handler) HandleRaw(req *mbserver.RawRequest) ([]byte, error) {
	// unknown function codes may write to the device
	if h.readOnly != ReadOnlyFalse {
		h.log.TRACE.Printf("deny: raw: client %s id %d func %02x", req.ClientAddr, req.UnitId, req.FunctionCode)
		return nil, mbserver.ErrIllegalFunction
	}

	h.log.TRACE.Printf("raw: client %s id %d func %02x data % x", req.ClientAddr, req.UnitId, req.FunctionCode, req.Payload)
	b, err := h.conn.Clone(req.UnitId).SendRaw(req.FunctionCode, req.Payload)
	h.logResult("raw", b, err)

	if errors.Is(err, modbus.ErrRawUnsupported) {
		return nil, mbserver.ErrIllegalFunction
	}

	return b, mapError(err)
}
