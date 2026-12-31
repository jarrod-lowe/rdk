package main

import (
	"encoding/binary"
	"fmt"
	"io"
	"maps"
	"math"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// fakeAlarms keeps the alarms and dashboards of CloudWatch in memory. The provider talks CBOR to it.
type fakeAlarms map[string]jsonMap // by name, or by dashboardKey

func dashboardKey(name any) string { return fmt.Sprintf("dashboard/%v", name) }

// cloudWatchAction is the action that a request asks of CloudWatch, or empty if it asks nothing of it.
func cloudWatchAction(r *http.Request) string {
	_, action, _ := strings.Cut(r.URL.Path, "/service/GraniteServiceVersion20100801/operation/")
	return action
}

// answer does what a request asks. ok is false for an action that it does not know.
func (f fakeAlarms) answer(w http.ResponseWriter, action string, body []byte) (ok bool) {
	in, _ := fromCBOR(body).(jsonMap)
	out := jsonMap{}
	names := func(field string) []string {
		var out []string
		list, _ := in[field].([]any)
		for _, n := range list {
			out = append(out, n.(string))
		}
		return out
	}
	switch action {
	case "PutMetricAlarm":
		name := in["AlarmName"].(string)
		in["AlarmArn"] = "arn:aws:cloudwatch:ap-southeast-2:123456789012:alarm:" + name
		f[name] = in
	case "DescribeAlarms":
		found := []any{}
		for _, name := range names("AlarmNames") {
			if a, there := f[name]; there {
				found = append(found, a)
			}
		}
		out["MetricAlarms"] = found
	case "ListTagsForResource":
		arn, _ := in["ResourceARN"].(string)
		tags, _ := f[arn[strings.LastIndex(arn, ":")+1:]]["Tags"].([]any)
		out["Tags"] = append([]any{}, tags...)
	case "DeleteAlarms":
		for _, name := range names("AlarmNames") {
			delete(f, name)
		}
	case "PutDashboard":
		f[dashboardKey(in["DashboardName"])] = in
		out["DashboardValidationMessages"] = []any{}
	case "GetDashboard":
		d, there := f[dashboardKey(in["DashboardName"])]
		if !there {
			w.Header().Set("Smithy-Protocol", "rpc-v2-cbor")
			w.Header().Set("Content-Type", "application/cbor")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write(toCBOR(nil, jsonMap{"__type": "com.amazonaws.cloudwatch#ResourceNotFound", "message": "not found"}))
			return true
		}
		out["DashboardArn"] = "arn:aws:cloudwatch::123456789012:dashboard/" + d["DashboardName"].(string)
		out["DashboardName"], out["DashboardBody"] = d["DashboardName"], d["DashboardBody"]
	case "DeleteDashboards":
		for _, name := range names("DashboardNames") {
			delete(f, dashboardKey(name))
		}
	default:
		w.WriteHeader(http.StatusBadRequest)
		return false
	}
	w.Header().Set("Smithy-Protocol", "rpc-v2-cbor")
	w.Header().Set("Content-Type", "application/cbor")
	_, _ = w.Write(toCBOR(nil, out))
	return true
}

// toCBOR adds a value to b. It knows what the fake sends back: RFC 8949, with 8 bytes for every number.
func toCBOR(b []byte, v any) []byte {
	head := func(major byte, n int) []byte {
		return binary.BigEndian.AppendUint64(append(b, major<<5|27), uint64(n))
	}
	switch v := v.(type) {
	case bool:
		if v {
			return append(b, 0xf5)
		}
		return append(b, 0xf4)
	case int:
		return head(0, v)
	case float64:
		return binary.BigEndian.AppendUint64(append(b, 0xfb), math.Float64bits(v))
	case string:
		return append(head(3, len(v)), v...)
	case []any:
		b = head(4, len(v))
		for _, item := range v {
			b = toCBOR(b, item)
		}
		return b
	case jsonMap:
		b = head(5, len(v))
		for _, key := range slices.Sorted(maps.Keys(v)) {
			b = toCBOR(toCBOR(b, key), v[key])
		}
		return b
	}
	panic(fmt.Sprintf("the fake cannot send a %T", v))
}

// fromCBOR is the value that b starts with, or an error for what AWS's client does not send.
func fromCBOR(b []byte) any {
	type end struct{}
	next := func(n int) []byte {
		if n > len(b) {
			panic(io.ErrUnexpectedEOF)
		}
		out := b[:n]
		b = b[n:]
		return out
	}
	var read func() any
	read = func() any {
		first := next(1)[0]
		major, small := first>>5, first&31
		n, open := uint64(small), small == 31
		if size := map[byte]int{24: 1, 25: 2, 26: 4, 27: 8}[small]; size > 0 {
			n = binary.BigEndian.Uint64(append(make([]byte, 8-size), next(size)...))
		}
		switch major {
		case 0:
			return int(n)
		case 1:
			return -1 - int(n)
		case 3:
			return string(next(int(n)))
		case 4, 5:
			list, m := []any{}, jsonMap{}
			for i := uint64(0); open || i < n; i++ {
				v := read()
				if v == (end{}) {
					break
				}
				if major == 4 {
					list = append(list, v)
				} else {
					m[v.(string)] = read()
				}
			}
			if major == 4 {
				return list
			}
			return m
		case 7:
			switch small {
			case 20, 21:
				return small == 21
			case 22:
				return nil
			case 26:
				return float64(math.Float32frombits(uint32(n)))
			case 27:
				return math.Float64frombits(n)
			case 31:
				return end{}
			}
		}
		panic(fmt.Sprintf("the fake cannot read a value that starts with %x", first))
	}
	return read()
}

func TestTheFakesCBOR(t *testing.T) {
	want := jsonMap{"a": []any{"x", true, false, 300, 0.5}, "b": jsonMap{"c": ""}}
	if diff := cmp.Diff(want, fromCBOR(toCBOR(nil, want))); diff != "" {
		t.Error(diff)
	}
	// As others write it: {_ "a": [_ 1, -2], "b": 1.5 in 4 bytes}
	if diff := cmp.Diff(jsonMap{"a": []any{1, -2}, "b": 1.5}, fromCBOR([]byte{0xbf, 0x61, 'a', 0x9f, 1, 0x21, 0xff, 0x61, 'b', 0xfa, 0x3f, 0xc0, 0, 0, 0xff})); diff != "" {
		t.Error(diff)
	}
}
