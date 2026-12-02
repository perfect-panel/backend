package v2board

import "encoding/binary"

// packUsers encodes {"users":[{id,uuid,speed_limit?,device_limit?}]}.
func packUsers(users []user) []byte {
	b := append([]byte{0x81}, packStr("users")...)
	b = append(b, 0xdd)
	b = binary.BigEndian.AppendUint32(b, uint32(len(users)))
	for _, u := range users {
		n := byte(2)
		if u.SpeedLimit > 0 {
			n++
		}
		if u.DeviceLimit > 0 {
			n++
		}
		b = append(b, 0x80|n)
		b = packInt(append(b, packStr("id")...), u.ID)
		b = append(append(b, packStr("uuid")...), packStr(u.UUID)...)
		if u.SpeedLimit > 0 {
			b = packInt(append(b, packStr("speed_limit")...), u.SpeedLimit)
		}
		if u.DeviceLimit > 0 {
			b = packInt(append(b, packStr("device_limit")...), u.DeviceLimit)
		}
	}
	return b
}

func packStr(s string) []byte {
	if len(s) < 32 {
		return append([]byte{0xa0 | byte(len(s))}, s...)
	}
	return append([]byte{0xd9, byte(len(s))}, s...) // uuids: < 256 bytes
}

func packInt(b []byte, v int64) []byte {
	switch {
	case v >= 0 && v < 128:
		return append(b, byte(v))
	case v >= 0 && v <= 0xffff:
		return binary.BigEndian.AppendUint16(append(b, 0xcd), uint16(v))
	case v >= 0 && v <= 0xffffffff:
		return binary.BigEndian.AppendUint32(append(b, 0xce), uint32(v))
	}
	return binary.BigEndian.AppendUint64(append(b, 0xd3), uint64(v))
}
