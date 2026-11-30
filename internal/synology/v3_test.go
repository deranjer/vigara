package synology

import (
	"testing"

	"github.com/gosnmp/gosnmp"
)

func TestV3ConfigRequiresAuthenticationAndEncryption(t *testing.T) {
	config := Config{Enabled: true, Target: "192.168.1.23:161", V3: &V3Credentials{
		Username: "fixture", AuthProtocol: "sha256",
		AuthPassword: "authentication-fixture", PrivacyPassword: "privacy-fixture",
	}}
	collector, err := New(config)
	if err != nil {
		t.Fatal(err)
	}
	client := collector.client.(*goSNMPClient).config
	security := client.SecurityParameters.(*gosnmp.UsmSecurityParameters)
	if client.Version != gosnmp.Version3 || client.MsgFlags != gosnmp.AuthPriv ||
		security.AuthenticationProtocol != gosnmp.SHA256 || security.PrivacyProtocol != gosnmp.AES {
		t.Fatal("unexpected SNMPv3 client security settings")
	}
	config.V3.PrivacyPassword = ""
	if _, err := New(config); err == nil {
		t.Fatal("v3 connection accepted missing privacy credentials")
	}
	config.V3 = nil
	config.Community = "fixture-community"
	collector, err = New(config)
	if err != nil {
		t.Fatal(err)
	}
	if collector.client.(*goSNMPClient).config.Version != gosnmp.Version2c {
		t.Fatal("legacy community configuration changed SNMP version")
	}
}
