package winfirewall

import (
	"encoding/binary"
	"net/netip"
	"runtime"
	"unsafe"
)

// Like the Linux guard, allow only the pinned server addresses off-tunnel.
func permitEndpoints(session uintptr, base *baseObjects, weight uint8, endpoints []netip.Addr) error {
	for _, ip := range endpoints {
		condition := wtFwpmFilterCondition0{fieldKey: cFWPM_CONDITION_IP_REMOTE_ADDRESS, matchType: cFWP_MATCH_EQUAL}
		v6 := wtFwpByteArray16{ip.As16()}
		if ip.Is4() {
			condition.conditionValue = wtFwpConditionValue0{_type: cFWP_UINT32, value: uintptr(binary.BigEndian.Uint32(ip.AsSlice()))}
		} else {
			condition.conditionValue = wtFwpConditionValue0{_type: cFWP_BYTE_ARRAY16_TYPE, value: uintptr(unsafe.Pointer(&v6))}
		}
		display, err := createWtFwpmDisplayData0("MorphNet pinned endpoint", "")
		if err != nil {
			return err
		}
		filter := wtFwpmFilter0{displayData: *display, providerKey: &base.provider, subLayerKey: base.filters, weight: filterWeight(weight), numFilterConditions: 1, filterCondition: &condition, action: wtFwpmAction0{_type: cFWP_ACTION_PERMIT}}
		if ip.Is4() {
			filter.layerKey = cFWPM_LAYER_ALE_AUTH_CONNECT_V4
		} else {
			filter.layerKey = cFWPM_LAYER_ALE_AUTH_CONNECT_V6
		}
		var id uint64
		if err = fwpmFilterAdd0(session, &filter, 0, &id); err != nil {
			return err
		}
		if ip.Is4() {
			filter.layerKey = cFWPM_LAYER_ALE_AUTH_RECV_ACCEPT_V4
		} else {
			filter.layerKey = cFWPM_LAYER_ALE_AUTH_RECV_ACCEPT_V6
		}
		if err = fwpmFilterAdd0(session, &filter, 0, &id); err != nil {
			return err
		}
		runtime.KeepAlive(v6)
	}
	return nil
}
