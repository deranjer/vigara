package tplink

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math/big"
	"net/url"
	"strconv"
	"strings"
)

const signatureBlock = 53

type sessionCrypto struct {
	key, iv  []byte
	sequence uint64
}

func newSessionCrypto(sequence uint64) (sessionCrypto, error) {
	var digits [aes.BlockSize * 2]byte
	i := 0
	for i < len(digits) {
		if _, err := rand.Read(digits[i : i+1]); err != nil {
			return sessionCrypto{}, errors.New("could not create router session key")
		}
		if digits[i] < 250 {
			digits[i] = '0' + digits[i]%10
			i++
		}
	}
	return sessionCrypto{key: digits[:aes.BlockSize], iv: digits[aes.BlockSize:], sequence: sequence}, nil
}

func parsePublicKey(parts []string) (*rsa.PublicKey, error) {
	invalid := errors.New("router supplied an invalid or unsupported RSA key")
	if len(parts) != 2 || len(parts[0]) < 256 || len(parts[0]) > 1024 || len(parts[1]) > 8 {
		return nil, invalid
	}
	raw, err := hex.DecodeString(parts[0])
	exponent, expErr := strconv.ParseUint(parts[1], 16, 31)
	modulus := new(big.Int).SetBytes(raw)
	if err != nil || expErr != nil || exponent < 3 || exponent%2 == 0 || modulus.BitLen() < 1024 || modulus.Bit(0) == 0 {
		return nil, invalid
	}
	return &rsa.PublicKey{N: modulus, E: int(exponent)}, nil
}

func (s sessionCrypto) keyFields() string {
	return "k=" + string(s.key) + "&i=" + string(s.iv)
}

func (s sessionCrypto) signatureFields(hash, data string) string {
	return "h=" + hash + "&s=" + strconv.FormatUint(s.sequence+uint64(len(data)), 10)
}

func (s sessionCrypto) encrypt(plain string) string {
	block, _ := aes.NewCipher(s.key)
	padding := aes.BlockSize - len(plain)%aes.BlockSize
	data := append([]byte(plain), bytes.Repeat([]byte{byte(padding)}, padding)...)
	cipher.NewCBCEncrypter(block, s.iv).CryptBlocks(data, data)
	return base64.StdEncoding.EncodeToString(data)
}

func (s sessionCrypto) decode(response []byte, target any) error {
	invalid := errors.New("router returned an invalid encrypted response")
	var wrapper struct {
		Data    json.RawMessage `json:"data"`
		Success *bool           `json:"success"`
	}
	if json.Unmarshal(response, &wrapper) != nil {
		return invalid
	}
	var encoded string
	if err := json.Unmarshal(wrapper.Data, &encoded); (err != nil || encoded == "") && wrapper.Success != nil && !*wrapper.Success {
		return decodeEnvelope(response, nil)
	}
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(data) == 0 || len(data)%aes.BlockSize != 0 {
		return invalid
	}
	block, _ := aes.NewCipher(s.key)
	cipher.NewCBCDecrypter(block, s.iv).CryptBlocks(data, data)
	padding := int(data[len(data)-1])
	if padding < 1 || padding > aes.BlockSize || !bytes.Equal(data[len(data)-padding:], bytes.Repeat([]byte{byte(padding)}, padding)) {
		return invalid
	}
	return decodeEnvelope(data[:len(data)-padding], target)
}

func (s sessionCrypto) loginForm(key *rsa.PublicKey, hash, data string) (string, error) {
	var signature strings.Builder
	remaining := s.keyFields() + "&" + s.signatureFields(hash, data)
	for len(remaining) != 0 {
		end := min(signatureBlock, len(remaining))
		// The firmware's RSA-OAEP exchange uses SHA-1 as its OAEP digest.
		encrypted, err := rsa.EncryptOAEP(sha1.New(), rand.Reader, key, []byte(remaining[:end]), nil)
		if err != nil {
			return "", errors.New("could not sign router login")
		}
		signature.WriteString(hex.EncodeToString(encrypted))
		remaining = remaining[end:]
	}
	return formData(signature.String(), data), nil
}

func (s sessionCrypto) requestForm(plain string) string {
	data := s.encrypt(plain)
	hash := sha256.Sum256([]byte(data))
	remaining := s.signatureFields(hex.EncodeToString(hash[:]), data)
	var signature strings.Builder
	for len(remaining) != 0 {
		end := min(signatureBlock, len(remaining))
		mac := hmac.New(sha256.New, []byte(s.keyFields()))
		_, _ = mac.Write([]byte(remaining[:end]))
		signature.WriteString(hex.EncodeToString(mac.Sum(nil)))
		remaining = remaining[end:]
	}
	return formData(signature.String(), data)
}

func formData(signature, data string) string {
	return "sign=" + url.QueryEscape(signature) + "&data=" + url.QueryEscape(data)
}
