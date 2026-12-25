package gateway

import (
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/miekg/dns"
)

func TestApexSOAHasConfiguredFields(t *testing.T) {
	addr, _ := newTestServer(t)
	r := ask(t, addr, testZone, dns.TypeSOA)
	if r.Rcode != dns.RcodeSuccess || len(r.Answer) != 1 {
		t.Fatalf("rcode = %s, answers = %d, want NOERROR and 1", dns.RcodeToString[r.Rcode], len(r.Answer))
	}
	soa, ok := r.Answer[0].(*dns.SOA)
	if !ok {
		t.Fatalf("answer = %T, want *dns.SOA", r.Answer[0])
	}
	want := dns.SOA{Ns: "ns1.example.net.", Mbox: "hostmaster.example.net.", Serial: 1, Refresh: 3600, Retry: 600, Expire: 604800, Minttl: 60}
	got := *soa
	got.Hdr, want.Hdr = dns.RR_Header{}, dns.RR_Header{}
	if got != want {
		t.Errorf("SOA = %+v, want %+v", got, want)
	}
	if soa.Hdr.Name != testZone {
		t.Errorf("SOA owner = %q, want %q", soa.Hdr.Name, testZone)
	}
}

func TestApexNSReturnsEachNSValue(t *testing.T) {
	addr, _ := newTestServer(t)
	r := ask(t, addr, testZone, dns.TypeNS)
	var got []string
	for _, rr := range r.Answer {
		ns, ok := rr.(*dns.NS)
		if !ok {
			t.Fatalf("answer = %T, want *dns.NS", rr)
		}
		got = append(got, ns.Ns)
	}
	if strings.Join(got, ",") != "ns1.example.net.,ns2.example.net." {
		t.Errorf("NS values = %v, want ns1.example.net. and ns2.example.net.", got)
	}
}

func TestApexOtherTypeReturnsNoError(t *testing.T) {
	addr, _ := newTestServer(t)
	wantRcode(t, addr, testZone, dns.TypeA, dns.RcodeSuccess)
	wantRcode(t, addr, testZone, dns.TypeTXT, dns.RcodeSuccess)
}

func TestAXFRReturnsREFUSEDWithNoRecords(t *testing.T) {
	addr, _ := newTestServer(t)
	for _, qtype := range []uint16{dns.TypeAXFR, dns.TypeIXFR} {
		r := ask(t, addr, testZone, qtype)
		if r.Rcode != dns.RcodeRefused {
			t.Errorf("type %d: rcode = %s, want REFUSED", qtype, dns.RcodeToString[r.Rcode])
		}
		if len(r.Answer)+len(r.Ns) != 0 {
			t.Errorf("type %d: answer and authority hold %d records, want 0", qtype, len(r.Answer)+len(r.Ns))
		}
	}
}

func TestAnswerInZoneSetsAA(t *testing.T) {
	addr, _ := newTestServer(t)
	for _, name := range []string{testZone, "quicknet." + testZone, "foo." + testZone} {
		if r := ask(t, addr, name, dns.TypeSOA); !r.Authoritative {
			t.Errorf("%s: AA = false, want true", name)
		}
	}
}

func TestAnswerOutsideZoneClearsAA(t *testing.T) {
	addr, _ := newTestServer(t)
	r := ask(t, addr, "round.1000.quicknet.example.org.", dns.TypeTXT)
	if r.Authoritative {
		t.Error("AA = true, want false")
	}
}

func TestAnswerClearsRAWhenQueryHasRD(t *testing.T) {
	addr, _ := newTestServer(t)
	m := new(dns.Msg)
	m.SetQuestion(testZone, dns.TypeSOA)
	m.RecursionDesired = true
	r := exchange(t, "udp", addr, m)
	if r.RecursionAvailable {
		t.Error("RA = true, want false")
	}
}

func TestAnswerHasOPTOnlyWhenQueryHasOPT(t *testing.T) {
	addr, _ := newTestServer(t)
	queries := map[string]func() *dns.Msg{
		"apex SOA": func() *dns.Msg { return new(dns.Msg).SetQuestion(testZone, dns.TypeSOA) },
		"no question": func() *dns.Msg {
			m := new(dns.Msg)
			m.Id = dns.Id()
			return m
		},
		"update": func() *dns.Msg {
			m := new(dns.Msg).SetQuestion(testZone, dns.TypeSOA)
			m.Opcode = dns.OpcodeUpdate
			return m
		},
	}
	for name, build := range queries {
		plain := exchange(t, "udp", addr, build())
		if plain.IsEdns0() != nil {
			t.Errorf("%s: answer has OPT for a query with no OPT", name)
		}
		m := build()
		m.SetEdns0(1232, false)
		r := exchange(t, "udp", addr, m)
		if r.IsEdns0() == nil {
			t.Errorf("%s: answer has no OPT for a query with OPT", name)
		}
	}
}

func TestDOBitChangesNothing(t *testing.T) {
	addr, _ := newTestServer(t)
	ask := func(do bool) *dns.Msg {
		m := new(dns.Msg).SetQuestion(testZone, dns.TypeSOA)
		m.SetEdns0(1232, do)
		return exchange(t, "udp", addr, m)
	}
	with, without := ask(true), ask(false)
	if with.IsEdns0().Do() {
		t.Error("answer to a DO query has DO set, want clear")
	}
	if fmt.Sprint(with.Answer, with.Rcode, with.Ns) != fmt.Sprint(without.Answer, without.Rcode, without.Ns) {
		t.Errorf("DO changed the answer: %v and %v", with.Answer, without.Answer)
	}
}

func TestAnyMapsToTXTAtRoundAndLatestNames(t *testing.T) {
	for _, kind := range []nameKind{nameRound, nameLatest} {
		if got := effectiveType(kind, dns.TypeANY); got != dns.TypeTXT {
			t.Errorf("kind %d: ANY maps to %d, want TXT", kind, got)
		}
	}
	for _, kind := range []nameKind{nameApex, nameChain, nameRoundParent} {
		if got := effectiveType(kind, dns.TypeANY); got != dns.TypeANY {
			t.Errorf("kind %d: ANY maps to %d, want ANY", kind, got)
		}
	}
	if got := effectiveType(nameRound, dns.TypeA); got != dns.TypeA {
		t.Errorf("A at a round name maps to %d, want A", got)
	}
}

func TestZeroAndTwoQuestionsReturnFORMERR(t *testing.T) {
	addr, _ := newTestServer(t)
	zero := new(dns.Msg)
	zero.Id = dns.Id()
	two := new(dns.Msg).SetQuestion(testZone, dns.TypeSOA)
	two.Question = append(two.Question, dns.Question{Name: testZone, Qtype: dns.TypeNS, Qclass: dns.ClassINET})
	for name, m := range map[string]*dns.Msg{"zero": zero, "two": two} {
		if r := exchange(t, "udp", addr, m); r.Rcode != dns.RcodeFormatError {
			t.Errorf("%s questions: rcode = %s, want FORMERR", name, dns.RcodeToString[r.Rcode])
		}
	}
}

func TestNotifyAndUpdateReturnNOTIMP(t *testing.T) {
	addr, _ := newTestServer(t)
	for _, op := range []int{dns.OpcodeNotify, dns.OpcodeUpdate, dns.OpcodeStatus} {
		m := new(dns.Msg).SetQuestion(testZone, dns.TypeSOA)
		m.Opcode = op
		r := exchange(t, "udp", addr, m)
		if r.Rcode != dns.RcodeNotImplemented {
			t.Errorf("opcode %d: rcode = %s, want NOTIMP", op, dns.RcodeToString[r.Rcode])
		}
		if len(r.Answer) != 0 {
			t.Errorf("opcode %d: answer holds %d records, want 0", op, len(r.Answer))
		}
	}
}

func TestChaosClassReturnsREFUSED(t *testing.T) {
	addr, _ := newTestServer(t)
	m := new(dns.Msg).SetQuestion(testZone, dns.TypeSOA)
	m.Question[0].Qclass = dns.ClassCHAOS
	r := exchange(t, "udp", addr, m)
	if r.Rcode != dns.RcodeRefused {
		t.Errorf("rcode = %s, want REFUSED", dns.RcodeToString[r.Rcode])
	}
	if len(r.Answer) != 0 {
		t.Errorf("answer holds %d records, want 0", len(r.Answer))
	}
}

func TestApexNSOverUDPSetsTCAboveClientSize(t *testing.T) {
	cfg := testConfig(t)
	cfg.NS = nil
	for i := 0; i < 20; i++ {
		cfg.NS = append(cfg.NS, fmt.Sprintf("ns%02d-%s.example.net.", i, strings.Repeat("x", 50)))
	}
	l := startListeners(t, cfg, &fakeSource{})
	query := func(size uint16) *dns.Msg {
		m := new(dns.Msg).SetQuestion(testZone, dns.TypeNS)
		if size != 0 {
			m.SetEdns0(size, false)
		}
		return m
	}

	small := exchange(t, "udp", l.Addr(), query(0))
	if !small.Truncated {
		t.Error("UDP answer with no OPT: TC = false, want true")
	}
	if len(small.Answer) >= len(cfg.NS) {
		t.Errorf("UDP answer with no OPT holds %d records, want fewer than %d", len(small.Answer), len(cfg.NS))
	}
	large := exchange(t, "udp", l.Addr(), query(4096))
	if large.Truncated || len(large.Answer) != len(cfg.NS) {
		t.Errorf("UDP answer with size 4096: TC = %v, records = %d, want false and %d", large.Truncated, len(large.Answer), len(cfg.NS))
	}
	tcp := exchange(t, "tcp", l.Addr(), query(0))
	if tcp.Truncated || len(tcp.Answer) != len(cfg.NS) {
		t.Errorf("TCP answer: TC = %v, records = %d, want false and %d", tcp.Truncated, len(tcp.Answer), len(cfg.NS))
	}
}

// RFC 6891 section 6.1.3: a responder that does not implement the requested EDNS version answers BADVERS
// with an OPT record of the highest version it implements.
func TestHigherEDNSVersionReturnsBADVERS(t *testing.T) {
	src := &fakeSource{}
	l := startListeners(t, testConfig(t), src)
	for _, network := range []string{"udp", "tcp"} {
		m := new(dns.Msg).SetQuestion(roundName(1000), dns.TypeTXT)
		m.SetEdns0(1232, false)
		m.IsEdns0().SetVersion(1)
		r := exchange(t, network, l.Addr(), m)
		if r.Rcode != dns.RcodeBadVers {
			t.Errorf("%s: rcode = %s, want BADVERS", network, dns.RcodeToString[r.Rcode])
		}
		opt := r.IsEdns0()
		if opt == nil {
			t.Errorf("%s: answer has no OPT record", network)
		} else if opt.Version() != 0 {
			t.Errorf("%s: OPT version = %d, want 0", network, opt.Version())
		}
		if len(r.Answer) != 0 {
			t.Errorf("%s: answer section holds %d records, want 0", network, len(r.Answer))
		}
		if r.Authoritative {
			t.Errorf("%s: AA = true, want false", network)
		}
	}
	if n := src.calls(); n != 0 {
		t.Errorf("Source calls = %d, want 0", n)
	}
}

// TestManyQuestionsGetHeaderOnlyFORMERR sends a cut packet with 33 questions that point to one long name.
// The DNS library repeats each question that it parsed, uncompressed and outside the UDP limit,
// so a spoofed query would send a much larger answer to the victim.
func TestManyQuestionsGetHeaderOnlyFORMERR(t *testing.T) {
	l := startListeners(t, testConfig(t), &fakeSource{})
	packet := []byte{0x12, 0x34, 0, 0, 0xff, 0xff, 0, 0, 0, 0, 0, 0}
	for range 3 {
		packet = append(packet, 63)
		packet = append(packet, strings.Repeat("a", 63)...)
	}
	packet = append(packet, 0, 0, 16, 0, 1)
	for range 33 {
		packet = append(packet, 0xc0, 12, 0, 16, 0, 1)
	}
	conn, err := net.Dial("udp", l.Addr())
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer func() { _ = conn.Close() }()
	if err := conn.SetDeadline(time.Now().Add(dnsWait)); err != nil {
		t.Fatalf("SetDeadline: %v", err)
	}
	if _, err := conn.Write(packet); err != nil {
		t.Fatalf("Write: %v", err)
	}
	buf := make([]byte, 65535)
	n, err := conn.Read(buf)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if rcode := int(buf[3] & 0x0f); n != 12 || rcode != dns.RcodeFormatError {
		t.Errorf("a query of %d octets got %d octets and RCODE %d, want 12 octets and FORMERR", len(packet), n, rcode)
	}
}

func TestQueryAbove512OctetsGetsAnswerWithOPT(t *testing.T) {
	l := startListeners(t, testConfig(t), &fakeSource{})
	m := new(dns.Msg).SetQuestion(testZone, dns.TypeSOA)
	m.SetEdns0(1232, false)
	m.IsEdns0().Option = append(m.IsEdns0().Option, &dns.EDNS0_PADDING{Padding: make([]byte, 600)})
	r := exchange(t, "udp", l.Addr(), m)
	if r.Rcode != dns.RcodeSuccess || r.IsEdns0() == nil {
		t.Errorf("a query of %d octets: rcode = %s, OPT = %v, want NOERROR and an OPT record", m.Len(), dns.RcodeToString[r.Rcode], r.IsEdns0())
	}
}

// RFC 8906 section 8.1.4 sends a header with an unknown opcode and no question, and it expects NOTIMP.
func TestUnknownOpcodeReturnsNOTIMPForEachQuestionCount(t *testing.T) {
	l := startListeners(t, testConfig(t), &fakeSource{})
	for _, questions := range []int{0, 1, 2} {
		m := &dns.Msg{MsgHdr: dns.MsgHdr{Id: dns.Id(), Opcode: 15}}
		for range questions {
			m.Question = append(m.Question, dns.Question{Name: testZone, Qtype: dns.TypeSOA, Qclass: dns.ClassINET})
		}
		if r := exchange(t, "udp", l.Addr(), m); r.Rcode != dns.RcodeNotImplemented {
			t.Errorf("%d questions: rcode = %s, want NOTIMP", questions, dns.RcodeToString[r.Rcode])
		}
	}
}

// RFC 6891 section 6.1.1: a query with more than one OPT record gets FORMERR.
func TestTwoOPTRecordsReturnFORMERR(t *testing.T) {
	l := startListeners(t, testConfig(t), &fakeSource{})
	for _, versions := range [][]uint8{{0, 0}, {0, 1}, {1, 0}} {
		m := new(dns.Msg).SetQuestion(testZone, dns.TypeSOA)
		for _, v := range versions {
			opt := &dns.OPT{Hdr: dns.RR_Header{Name: ".", Rrtype: dns.TypeOPT}}
			opt.SetUDPSize(1232)
			opt.SetVersion(v)
			m.Extra = append(m.Extra, opt)
		}
		if r := exchange(t, "udp", l.Addr(), m); r.Rcode != dns.RcodeFormatError {
			t.Errorf("versions %v: rcode = %s, want FORMERR", versions, dns.RcodeToString[r.Rcode])
		}
	}
}

// TestListenersPassUpdateToHandler shows that both servers use acceptQuery.
// The default function of the library answers UPDATE itself, with no OPT record and with no UDP limit.
func TestListenersPassUpdateToHandler(t *testing.T) {
	l := startListeners(t, testConfig(t), &fakeSource{})
	for _, network := range []string{"udp", "tcp"} {
		m := new(dns.Msg).SetUpdate(testZone)
		m.SetEdns0(1232, false)
		r := exchange(t, network, l.Addr(), m)
		if r.Rcode != dns.RcodeNotImplemented || r.IsEdns0() == nil {
			t.Errorf("%s: rcode = %s, OPT = %v, want NOTIMP and an OPT record", network, dns.RcodeToString[r.Rcode], r.IsEdns0())
		}
	}
}

func TestAnswerAnnouncesUDPSize1232(t *testing.T) {
	l := startListeners(t, testConfig(t), &fakeSource{})
	m := new(dns.Msg).SetQuestion(testZone, dns.TypeSOA)
	m.SetEdns0(4096, false)
	if opt := exchange(t, "udp", l.Addr(), m).IsEdns0(); opt == nil || opt.UDPSize() != 1232 {
		t.Errorf("OPT = %v, want a UDP size of 1232", opt)
	}
}
