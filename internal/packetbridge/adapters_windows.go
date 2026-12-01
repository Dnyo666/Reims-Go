//go:build windows

package packetbridge

import (
	"context"
	"fmt"
	"runtime"
	"sort"
	"strconv"

	"github.com/Nwflower/reims-go/internal/networkmsg"
	ole "github.com/go-ole/go-ole"
	"github.com/go-ole/go-ole/oleutil"
)

// ListAdapters 直接查询 CIM，不启动脚本或修改绑定、地址、路由。
func ListAdapters(ctx context.Context) ([]Adapter, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	err := ole.CoInitializeEx(0, ole.COINIT_MULTITHREADED)
	if code, ok := err.(*ole.OleError); ok && code.Code() == 0x80010106 {
		err = ole.CoInitializeEx(0, ole.COINIT_APARTMENTTHREADED)
	}
	if code, ok := err.(*ole.OleError); ok && code.Code() == 1 {
		err = nil
	}
	if err != nil {
		return nil, err
	}
	defer ole.CoUninitialize()
	unknown, err := oleutil.CreateObject("WbemScripting.SWbemLocator")
	if err != nil {
		return nil, err
	}
	defer unknown.Release()
	locator, err := unknown.QueryInterface(ole.IID_IDispatch)
	if err != nil {
		return nil, err
	}
	defer locator.Release()
	services, err := oleutil.CallMethod(locator, "ConnectServer", ".", `ROOT\StandardCimv2`)
	if err != nil {
		return nil, err
	}
	defer services.Clear()
	rows, err := oleutil.CallMethod(services.ToIDispatch(), "ExecQuery", "SELECT Name,InterfaceGuid,InterfaceIndex,InterfaceDescription,InterfaceOperationalStatus,TransmitLinkSpeed FROM MSFT_NetAdapter WHERE HardwareInterface=True")
	if err != nil {
		return nil, networkmsg.Error("wmi_query", err, "name", "MSFT_NetAdapter")
	}
	defer rows.Clear()
	result := make([]Adapter, 0)
	err = oleutil.ForEach(rows.ToIDispatch(), func(item *ole.VARIANT) error {
		defer item.Clear()
		if err := ctx.Err(); err != nil {
			return err
		}
		values := make(map[string]string)
		for _, field := range []string{"Name", "InterfaceGuid", "InterfaceIndex", "InterfaceDescription", "InterfaceOperationalStatus", "TransmitLinkSpeed"} {
			value, err := oleutil.GetProperty(item.ToIDispatch(), field)
			if err != nil {
				return err
			}
			if value.Value() != nil {
				values[field] = fmt.Sprint(value.Value())
			}
			value.Clear()
		}
		index, err := strconv.Atoi(values["InterfaceIndex"])
		if err != nil || index <= 0 || values["InterfaceGuid"] == "" {
			return networkmsg.Error("physical_uplink_select", err)
		}
		speed, _ := strconv.ParseFloat(values["TransmitLinkSpeed"], 64)
		label := fmt.Sprintf("%.0f Mbps", speed/1e6)
		if speed >= 1e9 {
			label = fmt.Sprintf("%.0f Gbps", speed/1e9)
		}
		status := "Disconnected"
		if values["InterfaceOperationalStatus"] == "1" {
			status = "Up"
		}
		result = append(result, Adapter{Index: index, GUID: values["InterfaceGuid"], Name: values["Name"], Description: values["InterfaceDescription"], Status: status, Speed: label})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Index < result[j].Index })
	return result, ctx.Err()
}
