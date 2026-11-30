package synology

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/gosnmp/gosnmp"
)

const (
	DefaultBrowseRoot = ".1.3.6.1.4.1.6574"
	browsePageSize    = 32
	browseValueLimit  = 512
)

type BrowseRow struct {
	OID       string `json:"oid"`
	Type      string `json:"type"`
	Value     string `json:"value"`
	Truncated bool   `json:"truncated,omitempty"`
}

type BrowsePage struct {
	Rows []BrowseRow `json:"rows"`
	Next string      `json:"next,omitempty"`
}

// Browse performs a bounded read-only walk of an OID subtree on the configured NAS.
func (c *Collector) Browse(ctx context.Context, root, after string) (BrowsePage, error) {
	client, ok := c.client.(*goSNMPClient)
	if !ok {
		return BrowsePage{}, errors.New("SNMP browse client is unavailable")
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	session, err := client.connect(ctx)
	if err != nil {
		return BrowsePage{}, err
	}
	defer session.Conn.Close()
	stopCancel := context.AfterFunc(ctx, func() { _ = session.Conn.Close() })
	defer stopCancel()
	page, err := walkPage(ctx, session, root, after)
	if err != nil || root != after || len(page.Rows) != 0 {
		return page, err
	}
	// A leaf can be requested directly even though GETBULK starts after the cursor.
	response, err := session.Get([]string{root})
	if err == nil && response.PDUType == gosnmp.GetResponse && response.Error == gosnmp.NoError && len(response.Variables) == 1 {
		item := response.Variables[0]
		if item.Name == root && availableBrowseValue(item.Type) {
			page.Rows = append(page.Rows, browseRow(item))
		}
	}
	return page, nil
}

// BrowseRoots validates canonical numeric OIDs and confines a pagination cursor to its subtree.
func BrowseRoots(root, after string) (string, string, error) {
	root = strings.TrimSpace(root)
	if root == "" {
		root = DefaultBrowseRoot
	}
	root, ok := browseOID(root)
	if !ok {
		return "", "", errors.New("enter a valid numeric OID")
	}
	if after == "" {
		return root, root, nil
	}
	cursor, ok := browseOID(after)
	if !ok || !strings.HasPrefix(cursor, root+".") {
		return "", "", errors.New("invalid MIB browse cursor")
	}
	return root, cursor, nil
}

func browseOID(value string) (string, bool) {
	if len(value) > 512 {
		return "", false
	}
	parts, err := parseOID(value)
	if err != nil || len(parts) > 128 || parts[0] > 2 || (parts[0] < 2 && parts[1] > 39) {
		return "", false
	}
	var b strings.Builder
	for _, part := range parts {
		b.WriteByte('.')
		b.WriteString(strconv.FormatUint(part, 10))
	}
	return b.String(), true
}

type bulkReader interface {
	GetBulk([]string, uint8, uint32) (*gosnmp.SnmpPacket, error)
}

func walkPage(ctx context.Context, client bulkReader, root, cursor string) (BrowsePage, error) {
	page := BrowsePage{Rows: make([]BrowseRow, 0, browsePageSize)}
	repetitions := uint32(8)
	for {
		if err := ctx.Err(); err != nil {
			return BrowsePage{}, err
		}
		packet, err := client.GetBulk([]string{cursor}, 0, min(repetitions, uint32(browsePageSize+1-len(page.Rows))))
		if err != nil {
			return BrowsePage{}, err
		}
		if packet.PDUType != gosnmp.GetResponse {
			return BrowsePage{}, errors.New("unexpected SNMP browse response")
		}
		if packet.Error == gosnmp.TooBig && repetitions > 1 {
			repetitions = 1
			continue
		}
		if packet.Error != gosnmp.NoError {
			return BrowsePage{}, errors.New("NAS rejected the SNMP browse request")
		}
		if len(packet.Variables) == 0 {
			return page, nil
		}
		for _, item := range packet.Variables {
			if !availableBrowseValue(item.Type) || !strings.HasPrefix(item.Name, root+".") {
				return page, nil
			}
			if !oidLess(cursor, item.Name) || len(item.Name) > 512 {
				return BrowsePage{}, errors.New("invalid OID order in SNMP browse response")
			}
			if len(page.Rows) == browsePageSize {
				page.Next = cursor
				return page, nil
			}
			cursor = item.Name
			page.Rows = append(page.Rows, browseRow(item))
		}
	}
}

func availableBrowseValue(kind gosnmp.Asn1BER) bool {
	return kind != gosnmp.EndOfMibView && kind != gosnmp.NoSuchObject && kind != gosnmp.NoSuchInstance
}

func browseRow(item gosnmp.SnmpPDU) BrowseRow {
	value, truncated := formatBrowseValue(item.Value)
	return BrowseRow{OID: item.Name, Type: item.Type.String(), Value: value, Truncated: truncated}
}

func formatBrowseValue(value any) (string, bool) {
	switch v := value.(type) {
	case []byte:
		text := string(v[:min(len(v), browseValueLimit)])
		if utf8.ValidString(text) && !strings.ContainsFunc(text, unicode.IsControl) {
			return text, len(v) > browseValueLimit
		}
		return "0x" + hex.EncodeToString(v[:min(len(v), browseValueLimit/2)]), len(v) > browseValueLimit/2
	case nil:
		return "", false
	default:
		text := fmt.Sprint(value)
		return strings.ToValidUTF8(text[:min(len(text), browseValueLimit)], "\uFFFD"), len(text) > browseValueLimit
	}
}
