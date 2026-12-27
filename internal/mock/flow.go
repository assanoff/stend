package mock

import (
	"cmp"
	"net/url"
	"slices"
	"strconv"
	"time"
)

// FlowOptions name the request headers that identify the caller and the
// target of a request in a flow diagram.
type FlowOptions struct {
	SrcHeader  string
	DestHeader string
}

// FlowStep is one arrow of a sequence diagram built from the history.
type FlowStep struct {
	Type    string    `json:"type" yaml:"type"`
	Message string    `json:"message" yaml:"message"`
	From    string    `json:"from" yaml:"from"`
	To      string    `json:"to" yaml:"to"`
	Date    time.Time `json:"date" yaml:"date"`
}

const (
	flowClient = "Client"
	flowServer = "MockServer"
)

// Flow turns the history of a session into diagram steps ordered by time:
// the request and the answer of every record, plus the hop to the upstream
// of a forwarding stub or a note that a stub answered.
func Flow(s *Session, opts FlowOptions) []FlowStep {
	byID := make(map[string]*Stub, len(s.Mocks))
	for _, st := range s.Mocks {
		byID[st.id()] = st
	}
	upstreams := map[string]string{}
	steps := []FlowStep{}
	for _, r := range s.History {
		caller := cmp.Or(r.Request.Headers.Get(opts.SrcHeader), flowClient)
		target := cmp.Or(r.Request.Headers.Get(opts.DestHeader), flowServer)
		call := r.Request.Method + " " + r.Request.Path + queryText(r.Request.QueryParams)
		status := strconv.Itoa(r.Response.Status)
		steps = append(steps,
			FlowStep{Type: "request", Message: call, From: caller, To: flowServer, Date: r.Request.Date},
			FlowStep{Type: "response", Message: status, From: flowServer, To: caller, Date: r.Response.Date},
		)
		// What happens in between is a nanosecond off, to sort between the two.
		relayed, returned := r.Request.Date.Add(time.Nanosecond), r.Response.Date.Add(-time.Nanosecond)
		if r.Hit.MockID == "" {
			continue
		}
		st := byID[r.Hit.MockID]
		if st == nil || st.Forward == nil {
			steps = append(steps,
				FlowStep{Type: "processing", Message: "use response mock", From: flowServer, To: flowServer, Date: returned},
			)
			continue
		}
		if target == flowServer {
			host := st.Forward.Host
			if u, err := url.Parse(host); err == nil { // else it is shown as written
				host = u.Host
			}
			if upstreams[host] == "" {
				upstreams[host] = "Endpoint" + strconv.Itoa(len(upstreams)+1)
			}
			target = upstreams[host]
		}
		steps = append(steps,
			FlowStep{Type: "request", Message: call, From: flowServer, To: target, Date: relayed},
			FlowStep{Type: "response", Message: status, From: target, To: flowServer, Date: returned},
		)
	}
	slices.SortStableFunc(steps, func(a, b FlowStep) int {
		return a.Date.Compare(b.Date)
	})
	return steps
}

// queryText renders query parameters as "?a=1&b=2" (unescaped when
// possible), or "" when there are none.
func queryText(q url.Values) string {
	text := q.Encode()
	if plain, err := url.QueryUnescape(text); err == nil {
		text = plain
	}
	if text == "" {
		return ""
	}
	return "?" + text
}
