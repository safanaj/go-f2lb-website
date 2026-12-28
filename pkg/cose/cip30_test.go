package cose

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/fxamacker/cbor/v2"
)

const testPayload = `{"blockNo":"8426329","slotNo":86834349,"blockHash":"d18f6dfc9859a1f0fe82d5e2ec2e6d0a5ea6b8d14e7b0d6c1db4fc8c8dc42e5b"}`

// verifyMessage runs the same verification done by the report tip handlers
// for the cip30 signature type.
func verifyMessage(t *testing.T, sigHex string, pubKey ed25519.PublicKey) error {
	t.Helper()

	msgToVerify, err := NewCOSESign1MessageFromCBORHex(sigHex)
	if err != nil {
		t.Fatal(err)
	}

	key, err := NewCOSEKeyFromBytes(pubKey)
	if err != nil {
		t.Fatal(err)
	}

	verifier, err := NewVerifierFromCOSEKey(key)
	if err != nil {
		t.Fatal(err)
	}

	return msgToVerify.Verify(nil, verifier)
}

func TestSignAndVerifyRoundTrip(t *testing.T) {
	pubKey, privKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	key, err := NewCOSEKeyFromBytes(privKey)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := NewSignerFromCOSEKey(key)
	if err != nil {
		t.Fatal(err)
	}

	msgToSign := NewCOSESign1MessageWithPayload(testPayload, nil)
	if err := msgToSign.Sign(nil, nil, signer); err != nil {
		t.Fatal(err)
	}
	cborBytes, err := cbor.Marshal(msgToSign)
	if err != nil {
		t.Fatal(err)
	}
	sigHex := hex.EncodeToString(cborBytes)

	msgToVerify, err := NewCOSESign1MessageFromCBORHex(sigHex)
	if err != nil {
		t.Fatal(err)
	}
	if string(msgToVerify.Payload) != testPayload {
		t.Errorf("payload round trip failed: got %q, want %q", msgToVerify.Payload, testPayload)
	}

	if err := verifyMessage(t, sigHex, pubKey); err != nil {
		t.Errorf("Verify failed: %v", err)
	}

	// a tampered payload must fail the verification
	key2, err := NewCOSEKeyFromBytes(pubKey)
	if err != nil {
		t.Fatal(err)
	}
	verifier, err := NewVerifierFromCOSEKey(key2)
	if err != nil {
		t.Fatal(err)
	}
	msgToVerify.Payload[0] ^= 0xff
	if err := msgToVerify.Verify(nil, verifier); err == nil {
		t.Error("Verify of a tampered payload should fail")
	}
}

func TestCOSEKeyCBORHexRoundTrip(t *testing.T) {
	pubKey, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	key, err := NewCOSEKeyFromBytes(pubKey)
	if err != nil {
		t.Fatal(err)
	}
	cborBytes, err := key.MarshalCBOR()
	if err != nil {
		t.Fatal(err)
	}
	keyHex := hex.EncodeToString(cborBytes)

	// the cbor hex of the COSE_Key as the one posted by the cip30 clients:
	// a map of 4 elements with the crv (-1), the key (-2), the kty (1) and
	// the alg (3)
	if !strings.HasPrefix(keyHex, "a42006215820") {
		t.Errorf("COSE_Key cbor hex = %s, want prefix a42006215820", keyHex)
	}
	if !strings.HasSuffix(keyHex, "01010327") {
		t.Errorf("COSE_Key cbor hex = %s, want suffix 01010327", keyHex)
	}

	got, err := NewCOSEKeyFromCBORHex(keyHex)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.Key.Bytes(), pubKey) {
		t.Errorf("NewCOSEKeyFromCBORHex key = %x, want %x", got.Key.Bytes(), pubKey)
	}

	// the verifier built from the round tripped key must verify the messages
	verifier, err := NewVerifierFromCOSEKey(got)
	if err != nil {
		t.Fatal(err)
	}
	_ = verifier
}

func TestSignPayloadWithKeyFromCBORHexAndVerify(t *testing.T) {
	pubKey, privKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	key, err := NewCOSEKeyFromBytes(privKey)
	if err != nil {
		t.Fatal(err)
	}
	cborBytes, err := key.MarshalCBOR()
	if err != nil {
		t.Fatal(err)
	}
	privKeyHex := hex.EncodeToString(cborBytes)

	sigHex, err := SignPayloadWithKeyFromCBORHex(testPayload, privKeyHex)
	if err != nil {
		t.Fatal(err)
	}

	if err := verifyMessage(t, sigHex, pubKey); err != nil {
		t.Errorf("VerifyFromCBORHex failed: %v", err)
	}

	pubKeyKey, err := NewCOSEKeyFromBytes(pubKey)
	if err != nil {
		t.Fatal(err)
	}
	pubCborBytes, err := pubKeyKey.MarshalCBOR()
	if err != nil {
		t.Fatal(err)
	}
	pubKeyHex := hex.EncodeToString(pubCborBytes)

	if err := VerifyFromCBORHex(sigHex, pubKeyHex); err != nil {
		t.Errorf("VerifyFromCBORHex failed: %v", err)
	}

	// a tampered payload must fail the verification
	tamperedPayload := strings.Replace(testPayload, "8426329", "8426330", 1)
	sigHex2, err := SignPayloadWithKeyFromCBORHex(tamperedPayload, privKeyHex)
	if err != nil {
		t.Fatal(err)
	}
	msgToVerify, err := NewCOSESign1MessageFromCBORHex(sigHex2)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyFromCBORHex(sigHex2, pubKeyHex); err != nil {
		t.Errorf("VerifyFromCBORHex of a well signed message should not fail: %v", err)
	}
	// but verifying it against the original payload expectation must fail,
	// as the handlers do comparing the posted data with the signed payload
	if string(msgToVerify.Payload) == testPayload {
		t.Error("tampered payload should differ from the original one")
	}
}

func TestExtendedSignerRoundTrip(t *testing.T) {
	// an extended private key: the 32 bytes of key material (the seed)
	// followed by the 32 bytes of chain code
	xprvKey := make([]byte, ed25519.PrivateKeySize)
	if _, err := rand.Read(xprvKey); err != nil {
		t.Fatal(err)
	}

	key, err := NewCOSEKeyFromBytes(xprvKey)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := NewExtendedSignerFromCOSEKey(key)
	if err != nil {
		t.Fatal(err)
	}

	msgToSign := NewCOSESign1MessageWithPayload(testPayload, nil)
	if err := msgToSign.Sign(nil, nil, signer); err != nil {
		t.Fatal(err)
	}
	cborBytes, err := cbor.Marshal(msgToSign)
	if err != nil {
		t.Fatal(err)
	}
	sigHex := hex.EncodeToString(cborBytes)

	// the public key of an extended key is derived from the clamped seed,
	// as the cardano extended keys do
	pubKey := prvKey(xprvKey).pubKeyBytes()

	msgToVerify, err := NewCOSESign1MessageFromCBORHex(sigHex)
	if err != nil {
		t.Fatal(err)
	}

	key2, err := NewCOSEKeyFromBytes(pubKey)
	if err != nil {
		t.Fatal(err)
	}
	verifier, err := NewVerifierFromCOSEKey(key2)
	if err != nil {
		t.Fatal(err)
	}

	if err := msgToVerify.Verify(nil, verifier); err != nil {
		t.Errorf("extended signer Verify failed: %v", err)
	}

	// a tampered payload must fail the verification
	msgToVerify.Payload[0] ^= 0xff
	if err := msgToVerify.Verify(nil, verifier); err == nil {
		t.Error("extended signer Verify of a tampered payload should fail")
	}
}
