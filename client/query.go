package client

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/miekg/dns"
)

// ednsSize is the UDP size that a query advertises. It avoids IP fragmentation on most paths.
const ednsSize = 1232

// query sends one TXT query for name to the resolver and returns the answer records.
// It retries once over TCP when the answer has the TC bit. It sends no other query.
// The caller sets the time limit with ctx.
// A negative answer returns no records and no error. It can hold the CNAME and DNAME records of an alias.
// Each failure, and each RCODE other than NOERROR and NXDOMAIN, returns an error that wraps ErrTransport.
func (c *Client) query(ctx context.Context, name string) ([]dns.RR, error) {
	m := new(dns.Msg)
	m.SetQuestion(name, dns.TypeTXT)
	m.SetEdns0(ednsSize, false)

	r, err := c.exchange(ctx, "udp", m)
	// The library returns the header of a packet that it cannot unpack, so a cut TC answer also retries over TCP.
	if r != nil && r.Truncated {
		r, err = c.exchange(ctx, "tcp", m)
	}
	if err != nil {
		// The context error is the cause when the caller or the timeout ended the call.
		if ctxErr := ctx.Err(); ctxErr != nil {
			err = ctxErr
		}
		return nil, fmt.Errorf("%w: %w", ErrTransport, err)
	}
	switch r.Rcode {
	case dns.RcodeSuccess, dns.RcodeNameError:
		if !onlyAliases(r.Answer) {
			return r.Answer, nil
		}
		if err := checkNegative(m, r); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrTransport, err)
		}
		return nil, nil
	default:
		name, ok := dns.RcodeToString[r.Rcode]
		if !ok {
			name = strconv.Itoa(r.Rcode)
		}
		return nil, fmt.Errorf("%w: resolver answered %s", ErrTransport, name)
	}
}

// onlyAliases reports whether answer holds no record other than CNAME and DNAME.
// A resolver returns such an answer when an alias leads to a name with no TXT record (RFC 2308 section 2).
func onlyAliases(answer []dns.RR) bool {
	return !slices.ContainsFunc(answer, func(rr dns.RR) bool {
		t := rr.Header().Rrtype
		return t != dns.TypeCNAME && t != dns.TypeDNAME
	})
}

// checkNegative returns an error when r, which holds no TXT record, is not an answer to the query m.
// No signature covers a negative answer, so a broken resolver could otherwise make a published round look withheld.
func checkNegative(m, r *dns.Msg) error {
	if !r.Response || len(r.Question) != 1 {
		return errors.New("the resolver returned no answer to the query")
	}
	sent, got := m.Question[0], r.Question[0]
	if !strings.EqualFold(got.Name, sent.Name) || got.Qtype != sent.Qtype || got.Qclass != sent.Qclass {
		return errors.New("the resolver answered another question")
	}
	has := func(t uint16) bool {
		return slices.ContainsFunc(r.Ns, func(rr dns.RR) bool { return rr.Header().Rrtype == t })
	}
	// RFC 2308 section 2.2 separates a referral from NODATA: a referral has NS records and no SOA.
	if r.Rcode == dns.RcodeSuccess && has(dns.TypeNS) && !has(dns.TypeSOA) {
		return errors.New("the resolver returned a referral")
	}
	return nil
}

// exchange sends m to the resolver over network ("udp" or "tcp") and returns the answer.
// With an error, it can also return the header of an answer that does not parse.
// A cancel or a deadline of ctx closes the connection, because the library reads ctx.Deadline only.
func (c *Client) exchange(ctx context.Context, network string, m *dns.Msg) (*dns.Msg, error) {
	// The library read timeout defaults to 2 seconds, so the client sets its own limit.
	cl := &dns.Client{Net: network, Timeout: c.timeout, Dialer: c.dialer}
	co, err := cl.DialContext(ctx, c.resolver)
	if err != nil {
		return nil, err
	}
	defer func() { _ = co.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = co.Close() })
	defer stop()
	r, _, err := cl.ExchangeWithConnContext(context.Background(), m, co)
	// The library stops at the first packet that does not parse, even with a wrong ID.
	// An attacker who cannot see the query can send such a packet, and the real answer can still follow it.
	for network == "udp" && (errors.Is(err, dns.ErrShortRead) || r != nil && r.Id != m.Id) {
		r, err = co.ReadMsg()
	}
	return r, err
}
