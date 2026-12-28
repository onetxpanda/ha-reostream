package onvif

import (
	"strings"
	"testing"
	"time"
)

const evP = "/onvif/events_service"

func TestONVIFPullPointEvents(t *testing.T) {
	b := &fakeBackend{}
	srv := New(b, "frigate", "s3cret", false)
	broker := NewEventBroker("porch")
	srv.Events = broker
	ts := httptestServer(t, srv.Handler())

	// GetServices and GetCapabilities advertise Events.
	code, body := call(t, ts, dev, `<GetServices xmlns="http://www.onvif.org/ver10/device/wsdl"><IncludeCapability>false</IncludeCapability></GetServices>`)
	if code != 200 {
		t.Fatalf("GetServices %d\n%s", code, body)
	}
	mustContain(t, body, nsEvents, "/onvif/events_service")

	code, body = call(t, ts, dev, `<GetCapabilities xmlns="http://www.onvif.org/ver10/device/wsdl"><Category>All</Category></GetCapabilities>`)
	if code != 200 {
		t.Fatalf("GetCapabilities %d\n%s", code, body)
	}
	mustContain(t, body, "<tt:Events>", "<tt:WSPullPointSupport>true</tt:WSPullPointSupport>")

	// CreatePullPointSubscription returns subscription reference.
	code, body = call(t, ts, evP, `<CreatePullPointSubscription xmlns="http://www.onvif.org/ver10/events/wsdl"><InitialTerminationTime>PT10M</InitialTerminationTime></CreatePullPointSubscription>`)
	if code != 200 {
		t.Fatalf("CreatePullPointSubscription %d\n%s", code, body)
	}
	mustContain(t, body, "<tev:CreatePullPointSubscriptionResponse>", "<wsa:Address>", "?sub=")

	// Extract sub path from wsa:Address.
	i := strings.Index(body, "/onvif/events_service?sub=")
	if i < 0 {
		t.Fatalf("missing sub URL in %s", body)
	}
	j := strings.Index(body[i:], "<")
	subPath := body[i : i+j]

	// First PullMessages returns Initialized CellMotionDetector/Motion immediately.
	code, body = call(t, ts, subPath, `<PullMessages xmlns="http://www.onvif.org/ver10/events/wsdl"><Timeout>PT5S</Timeout><MessageLimit>10</MessageLimit></PullMessages>`)
	if code != 200 {
		t.Fatalf("first PullMessages %d\n%s", code, body)
	}
	mustContain(t, body, `PropertyOperation="Initialized"`, `tns1:RuleEngine/CellMotionDetector/Motion`, `Name="IsMotion" Value="false"`)

	// Publish motion=true while PullMessages is waiting.
	go func() {
		time.Sleep(50 * time.Millisecond)
		broker.Publish("motion", true, time.Now())
	}()
	code, body = call(t, ts, subPath, `<PullMessages xmlns="http://www.onvif.org/ver10/events/wsdl"><Timeout>PT5S</Timeout><MessageLimit>10</MessageLimit></PullMessages>`)
	if code != 200 {
		t.Fatalf("second PullMessages %d\n%s", code, body)
	}
	mustContain(t, body, `PropertyOperation="Changed"`, `Name="IsMotion" Value="true"`)

	// Renew and Unsubscribe succeed.
	code, body = call(t, ts, subPath, `<Renew xmlns="http://docs.oasis-open.org/wsn/b-2"><TerminationTime>PT10M</TerminationTime></Renew>`)
	if code != 200 {
		t.Fatalf("Renew %d\n%s", code, body)
	}
	mustContain(t, body, "<wsnt:RenewResponse>")

	code, body = call(t, ts, subPath, `<Unsubscribe xmlns="http://docs.oasis-open.org/wsn/b-2"/>`)
	if code != 200 {
		t.Fatalf("Unsubscribe %d\n%s", code, body)
	}
	mustContain(t, body, "<wsnt:UnsubscribeResponse/>")
}
