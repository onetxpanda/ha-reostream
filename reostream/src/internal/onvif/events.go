package onvif

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

const pathEvents = "/onvif/events_service"

type eventItem struct {
	topic     string
	propOp    string // "Initialized" or "Changed"
	dataName  string
	dataValue string
	at        time.Time
}

type pullSub struct {
	id      string
	expires time.Time
	mu      sync.Mutex
	queue   []eventItem
	notify  chan struct{}
}

// EventBroker holds current alarm state for one camera and fans out changes
// to active ONVIF PullPoint subscriptions.
type EventBroker struct {
	sourceToken string

	mu     sync.Mutex
	motion bool
	ai     map[string]bool
	subs   map[string]*pullSub
}

// NewEventBroker creates an ONVIF event broker for one camera.
func NewEventBroker(sourceToken string) *EventBroker {
	if sourceToken == "" {
		sourceToken = "VideoSource_1"
	}
	return &EventBroker{
		sourceToken: sourceToken,
		ai:          map[string]bool{},
		subs:        map[string]*pullSub{},
	}
}

// Publish records an alarm transition (kind="motion", "person", "animal",
// "vehicle", "package", "visitor") and pushes it to all active PullPoint
// subscriptions.
func (b *EventBroker) Publish(kind string, on bool, at time.Time) {
	if b == nil {
		return
	}
	if at.IsZero() {
		at = time.Now().UTC()
	}
	kind = strings.ToLower(strings.TrimSpace(kind))
	var items []eventItem

	b.mu.Lock()
	switch kind {
	case "motion":
		if b.motion != on {
			b.motion = on
			items = append(items, eventItem{
				topic:     "tns1:RuleEngine/CellMotionDetector/Motion",
				propOp:    "Changed",
				dataName:  "IsMotion",
				dataValue: strconv.FormatBool(on),
				at:        at.UTC(),
			})
		}
	case "visitor":
		if b.ai["visitor"] != on {
			b.ai["visitor"] = on
			items = append(items, eventItem{
				topic:     "tns1:RuleEngine/MyRuleDetector/Visitor",
				propOp:    "Changed",
				dataName:  "State",
				dataValue: strconv.FormatBool(on),
				at:        at.UTC(),
			})
		}
	case "person":
		if b.ai["person"] != on {
			b.ai["person"] = on
			items = append(items, eventItem{
				topic:     "tns1:RuleEngine/MyRuleDetector/PeopleDetect",
				propOp:    "Changed",
				dataName:  "State",
				dataValue: strconv.FormatBool(on),
				at:        at.UTC(),
			})
		}
	case "animal":
		if b.ai["animal"] != on {
			b.ai["animal"] = on
			items = append(items, eventItem{
				topic:     "tns1:RuleEngine/MyRuleDetector/DogCatDetect",
				propOp:    "Changed",
				dataName:  "State",
				dataValue: strconv.FormatBool(on),
				at:        at.UTC(),
			})
		}
	case "vehicle":
		if b.ai["vehicle"] != on {
			b.ai["vehicle"] = on
			items = append(items, eventItem{
				topic:     "tns1:RuleEngine/MyRuleDetector/VehicleDetect",
				propOp:    "Changed",
				dataName:  "State",
				dataValue: strconv.FormatBool(on),
				at:        at.UTC(),
			})
		}
	case "package":
		if b.ai["package"] != on {
			b.ai["package"] = on
			items = append(items, eventItem{
				topic:     "tns1:RuleEngine/MyRuleDetector/PackageDetect",
				propOp:    "Changed",
				dataName:  "State",
				dataValue: strconv.FormatBool(on),
				at:        at.UTC(),
			})
		}
	}
	subs := make([]*pullSub, 0, len(b.subs))
	now := time.Now().UTC()
	for id, s := range b.subs {
		if now.After(s.expires) {
			delete(b.subs, id)
			continue
		}
		subs = append(subs, s)
	}
	b.mu.Unlock()

	if len(items) == 0 {
		return
	}
	for _, s := range subs {
		s.push(items...)
	}
}

func (b *EventBroker) snapshotItems() []eventItem {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := time.Now().UTC()
	return []eventItem{
		{
			topic:     "tns1:RuleEngine/CellMotionDetector/Motion",
			propOp:    "Initialized",
			dataName:  "IsMotion",
			dataValue: strconv.FormatBool(b.motion),
			at:        now,
		},
	}
}

func (b *EventBroker) createSub(ttl time.Duration) *pullSub {
	if ttl <= 0 {
		ttl = 10 * time.Minute
	}
	var raw [8]byte
	_, _ = rand.Read(raw[:])
	id := hex.EncodeToString(raw[:])
	sub := &pullSub{
		id:      id,
		expires: time.Now().UTC().Add(ttl),
		queue:   b.snapshotItems(),
		notify:  make(chan struct{}, 1),
	}
	sub.signal()

	b.mu.Lock()
	now := time.Now().UTC()
	for k, existing := range b.subs {
		if now.After(existing.expires) {
			delete(b.subs, k)
		}
	}
	b.subs[id] = sub
	b.mu.Unlock()
	return sub
}

func (b *EventBroker) getSub(id string) *pullSub {
	b.mu.Lock()
	defer b.mu.Unlock()
	if id != "" {
		if s, ok := b.subs[id]; ok {
			return s
		}
	}
	// Fallback if a client omits query param and there is a single active sub.
	if len(b.subs) == 1 {
		for _, s := range b.subs {
			return s
		}
	}
	return nil
}

func (b *EventBroker) deleteSub(id string) {
	b.mu.Lock()
	delete(b.subs, id)
	b.mu.Unlock()
}

func (s *pullSub) signal() {
	select {
	case s.notify <- struct{}{}:
	default:
	}
}

func (s *pullSub) push(items ...eventItem) {
	s.mu.Lock()
	s.queue = append(s.queue, items...)
	if len(s.queue) > 64 {
		s.queue = s.queue[len(s.queue)-64:]
	}
	s.mu.Unlock()
	s.signal()
}

func (s *pullSub) drain(maxItems int) []eventItem {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.queue) == 0 {
		return nil
	}
	if maxItems <= 0 || maxItems >= len(s.queue) {
		out := s.queue
		s.queue = nil
		return out
	}
	out := append([]eventItem(nil), s.queue[:maxItems]...)
	s.queue = s.queue[maxItems:]
	if len(s.queue) > 0 {
		s.signal()
	}
	return out
}

func parseONVIFDuration(s string, fallback time.Duration) time.Duration {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "PT") {
		return fallback
	}
	rest := strings.TrimPrefix(s, "PT")
	var total time.Duration
	num := ""
	for _, r := range rest {
		switch {
		case (r >= '0' && r <= '9') || r == '.':
			num += string(r)
		case r == 'H':
			if v, err := strconv.ParseFloat(num, 64); err == nil {
				total += time.Duration(v * float64(time.Hour))
			}
			num = ""
		case r == 'M':
			if v, err := strconv.ParseFloat(num, 64); err == nil {
				total += time.Duration(v * float64(time.Minute))
			}
			num = ""
		case r == 'S':
			if v, err := strconv.ParseFloat(num, 64); err == nil {
				total += time.Duration(v * float64(time.Second))
			}
			num = ""
		}
	}
	if total <= 0 {
		return fallback
	}
	return total
}

func (s *Server) events(q *request) bool {
	if s.Events == nil {
		return false
	}
	switch q.op {
	case "GetServiceCapabilities":
		reply(q, `<tev:GetServiceCapabilitiesResponse>`+
			`<tev:Capabilities WSSubscriptionPolicySupport="false" WSPullPointSupport="true" `+
			`WSPausableSubscriptionManagerInterfaceSupport="false" MaxNotificationProducers="16" `+
			`MaxPullPoints="16" PersistentNotificationStorage="false"/>`+
			`</tev:GetServiceCapabilitiesResponse>`)
	case "GetEventProperties":
		reply(q, `<tev:GetEventPropertiesResponse>`+
			`<tev:TopicNamespaceLocation>http://www.onvif.org/onvif/ver10/topics/topicns.xml</tev:TopicNamespaceLocation>`+
			`<wsnt:FixedTopicSet>true</wsnt:FixedTopicSet>`+
			`<wstop:TopicSet>`+
			`<tns1:RuleEngine>`+
			`<CellMotionDetector><Motion wstop:topic="true"><tt:MessageDescription IsProperty="true">`+
			`<tt:Source><tt:SimpleItemDescription Name="VideoSourceConfigurationToken" Type="tt:ReferenceToken"/>`+
			`<tt:SimpleItemDescription Name="VideoAnalyticsConfigurationToken" Type="tt:ReferenceToken"/>`+
			`<tt:SimpleItemDescription Name="Rule" Type="xs:string"/></tt:Source>`+
			`<tt:Data><tt:SimpleItemDescription Name="IsMotion" Type="xs:boolean"/></tt:Data>`+
			`</tt:MessageDescription></Motion></CellMotionDetector>`+
			`<MyRuleDetector>`+
			`<PeopleDetect wstop:topic="true"><tt:MessageDescription IsProperty="true"><tt:Source><tt:SimpleItemDescription Name="Source" Type="tt:ReferenceToken"/></tt:Source><tt:Data><tt:SimpleItemDescription Name="State" Type="xs:boolean"/></tt:Data></tt:MessageDescription></PeopleDetect>`+
			`<DogCatDetect wstop:topic="true"><tt:MessageDescription IsProperty="true"><tt:Source><tt:SimpleItemDescription Name="Source" Type="tt:ReferenceToken"/></tt:Source><tt:Data><tt:SimpleItemDescription Name="State" Type="xs:boolean"/></tt:Data></tt:MessageDescription></DogCatDetect>`+
			`<VehicleDetect wstop:topic="true"><tt:MessageDescription IsProperty="true"><tt:Source><tt:SimpleItemDescription Name="Source" Type="tt:ReferenceToken"/></tt:Source><tt:Data><tt:SimpleItemDescription Name="State" Type="xs:boolean"/></tt:Data></tt:MessageDescription></VehicleDetect>`+
			`<PackageDetect wstop:topic="true"><tt:MessageDescription IsProperty="true"><tt:Source><tt:SimpleItemDescription Name="Source" Type="tt:ReferenceToken"/></tt:Source><tt:Data><tt:SimpleItemDescription Name="State" Type="xs:boolean"/></tt:Data></tt:MessageDescription></PackageDetect>`+
			`<Visitor wstop:topic="true"><tt:MessageDescription IsProperty="true"><tt:Source><tt:SimpleItemDescription Name="Source" Type="tt:ReferenceToken"/></tt:Source><tt:Data><tt:SimpleItemDescription Name="State" Type="xs:boolean"/></tt:Data></tt:MessageDescription></Visitor>`+
			`</MyRuleDetector>`+
			`</tns1:RuleEngine>`+
			`</wstop:TopicSet>`+
			`<wsnt:TopicExpressionDialect>http://www.onvif.org/ver10/tev/topicExpression/ConcreteSet</wsnt:TopicExpressionDialect>`+
			`<tev:MessageContentFilterDialect>http://www.onvif.org/ver10/tev/messageContentFilter/ItemFilter</tev:MessageContentFilterDialect>`+
			`</tev:GetEventPropertiesResponse>`)
	case "CreatePullPointSubscription":
		var in struct {
			InitialTerminationTime string `xml:"InitialTerminationTime"`
		}
		_ = q.decode(&in)
		ttl := parseONVIFDuration(in.InitialTerminationTime, 10*time.Minute)
		if ttl < time.Minute {
			ttl = time.Minute
		}
		if ttl > time.Hour {
			ttl = time.Hour
		}
		sub := s.Events.createSub(ttl)
		now := time.Now().UTC()
		subURL := q.xaddr(pathEvents + "?sub=" + sub.id)
		reply(q, fmt.Sprintf(`<tev:CreatePullPointSubscriptionResponse>`+
			`<tev:SubscriptionReference><wsa:Address>%s</wsa:Address></tev:SubscriptionReference>`+
			`<wsnt:CurrentTime>%s</wsnt:CurrentTime>`+
			`<wsnt:TerminationTime>%s</wsnt:TerminationTime>`+
			`</tev:CreatePullPointSubscriptionResponse>`,
			esc(subURL), now.Format(time.RFC3339), sub.expires.Format(time.RFC3339)))
	case "PullMessages":
		var in struct {
			Timeout      string `xml:"Timeout"`
			MessageLimit int    `xml:"MessageLimit"`
		}
		_ = q.decode(&in)
		subID := q.r.URL.Query().Get("sub")
		sub := s.Events.getSub(subID)
		if sub == nil {
			// Recreate transparently if client polls a stale sub after restart.
			sub = s.Events.createSub(10 * time.Minute)
		}
		timeout := parseONVIFDuration(in.Timeout, 10*time.Second)
		if timeout > 60*time.Second {
			timeout = 60 * time.Second
		}
		limit := in.MessageLimit
		if limit <= 0 {
			limit = 16
		}
		items := sub.drain(limit)
		if len(items) == 0 && timeout > 0 {
			timer := time.NewTimer(timeout)
			defer timer.Stop()
			for len(items) == 0 {
				select {
				case <-sub.notify:
					items = sub.drain(limit)
				case <-timer.C:
					goto doneWait
				case <-q.r.Context().Done():
					return true
				}
			}
		}
	doneWait:
		now := time.Now().UTC()
		s.Events.mu.Lock()
		sub.expires = now.Add(10 * time.Minute)
		exp := sub.expires
		s.Events.mu.Unlock()

		var b strings.Builder
		fmt.Fprintf(&b, `<tev:PullMessagesResponse><tev:CurrentTime>%s</tev:CurrentTime><tev:TerminationTime>%s</tev:TerminationTime>`,
			now.Format(time.RFC3339), exp.Format(time.RFC3339))
		for _, it := range items {
			srcXML := fmt.Sprintf(`<tt:SimpleItem Name="Source" Value="%s"/>`, esc(s.Events.sourceToken))
			if strings.Contains(it.topic, "CellMotionDetector") {
				srcXML = fmt.Sprintf(`<tt:SimpleItem Name="VideoSourceConfigurationToken" Value="%s"/>`+
					`<tt:SimpleItem Name="VideoAnalyticsConfigurationToken" Value="Analytics_1"/>`+
					`<tt:SimpleItem Name="Rule" Value="MotionDetector"/>`, esc(s.Events.sourceToken))
			}
			fmt.Fprintf(&b, `<wsnt:NotificationMessage>`+
				`<wsnt:Topic Dialect="http://www.onvif.org/ver10/tev/topicExpression/ConcreteSet">%s</wsnt:Topic>`+
				`<wsnt:Message><tt:Message UtcTime="%s" PropertyOperation="%s">`+
				`<tt:Source>%s</tt:Source>`+
				`<tt:Data><tt:SimpleItem Name="%s" Value="%s"/></tt:Data>`+
				`</tt:Message></wsnt:Message></wsnt:NotificationMessage>`,
				esc(it.topic), it.at.UTC().Format(time.RFC3339), esc(it.propOp),
				srcXML, esc(it.dataName), esc(it.dataValue))
		}
		b.WriteString(`</tev:PullMessagesResponse>`)
		reply(q, b.String())
	case "Renew":
		var in struct {
			TerminationTime string `xml:"TerminationTime"`
		}
		_ = q.decode(&in)
		ttl := parseONVIFDuration(in.TerminationTime, 10*time.Minute)
		if ttl < time.Minute {
			ttl = time.Minute
		}
		if ttl > time.Hour {
			ttl = time.Hour
		}
		now := time.Now().UTC()
		exp := now.Add(ttl)
		if sub := s.Events.getSub(q.r.URL.Query().Get("sub")); sub != nil {
			s.Events.mu.Lock()
			sub.expires = exp
			s.Events.mu.Unlock()
		}
		reply(q, fmt.Sprintf(`<wsnt:RenewResponse><wsnt:TerminationTime>%s</wsnt:TerminationTime><wsnt:CurrentTime>%s</wsnt:CurrentTime></wsnt:RenewResponse>`,
			exp.Format(time.RFC3339), now.Format(time.RFC3339)))
	case "Unsubscribe":
		if subID := q.r.URL.Query().Get("sub"); subID != "" {
			s.Events.deleteSub(subID)
		}
		reply(q, `<wsnt:UnsubscribeResponse/>`)
	case "SetSynchronizationPoint":
		if sub := s.Events.getSub(q.r.URL.Query().Get("sub")); sub != nil {
			sub.push(s.Events.snapshotItems()...)
		}
		reply(q, `<tev:SetSynchronizationPointResponse/>`)
	default:
		return false
	}
	return true
}
