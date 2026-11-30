package synology

import (
	"errors"
	"github.com/gosnmp/gosnmp"
	"strings"
)

// V3Credentials configure authenticated and encrypted SNMPv3 using USM and AES.
type V3Credentials struct {
	Username        string `json:"username"`
	AuthProtocol    string `json:"authProtocol"`
	AuthPassword    string `json:"authPassword"`
	PrivacyPassword string `json:"privacyPassword"`
}

func (c V3Credentials) Validate() error {
	_, err := c.securityParameters()
	return err
}

func (c V3Credentials) securityParameters() (*gosnmp.UsmSecurityParameters, error) {
	if !validDisplayString(c.Username, 1, 32) {
		return nil, errors.New("SNMPv3 username must be 1 to 32 printable ASCII characters without quotes, spaces, or backslashes")
	}
	if !validDisplayString(c.AuthPassword, 8, 127) || !validDisplayString(c.PrivacyPassword, 8, 127) {
		return nil, errors.New("SNMPv3 authentication and privacy passwords must each be 8 to 127 printable ASCII characters without quotes, spaces, or backslashes")
	}
	protocols := map[string]gosnmp.SnmpV3AuthProtocol{
		"sha": gosnmp.SHA, "sha224": gosnmp.SHA224, "sha256": gosnmp.SHA256,
		"sha384": gosnmp.SHA384, "sha512": gosnmp.SHA512,
	}
	auth, ok := protocols[c.AuthProtocol]
	if !ok {
		return nil, errors.New("select a supported SNMPv3 authentication protocol")
	}
	return &gosnmp.UsmSecurityParameters{
		UserName: c.Username, AuthenticationProtocol: auth, AuthenticationPassphrase: c.AuthPassword,
		PrivacyProtocol: gosnmp.AES, PrivacyPassphrase: c.PrivacyPassword,
	}, nil
}

func validDisplayString(value string, min, max int) bool {
	if len(value) < min || len(value) > max {
		return false
	}
	for _, ch := range value {
		if ch < '!' || ch > '~' || strings.ContainsRune("\\\"'", ch) {
			return false
		}
	}
	return true
}
