package utils

import (
	"bytes"
	"encoding/hex"
	"errors"
	"testing"
)

// vectors generated with libsodium crypto_vrf_ietfdraft03_prove/verify, the primitives used by cncli
var vrfTestVectors = []struct {
	seed, pk, msg, proof, hash []byte
}{
	{
		seed:  mustHex("4851ab50722ba33a0b7e187bb9a1f4f91b20d618ec4a3442e6ee616ae5745c54"),
		pk:    mustHex("a7a532b21261b4149d066ece5f721613871aa12943d802f845dbe7a20b3de940"),
		msg:   mustHex("74f2bab0f7b496db35967b365a4bedc0f6378888dea671ec307ee99e677fe21d"),
		proof: mustHex("6bf522b380a70309c63fc22de7fcad10f14f069c2c787e9152904c1456bee76615f3a046dd4ce608220c85af40b95b0160f3e2a5bc6ce806bef9237e9fb8f63a880cac87c7de263ae1fcc21002ef9506"),
		hash:  mustHex("a5d56346156f3f9c8cfefb62a7b51abd6894372a614c5ea412802597e5291551230c6f5f653b0f2d7ad86f7de8245d0b5d27843399dac91ee48e6835b2123049"),
	},
	{
		seed:  mustHex("595b6884aa843382c7163a51f18866056c35b3affc620e832e243abc4d0722a9"),
		pk:    mustHex("4d33b42f318dc674559a7a58b2ffb9497c46b4ba2db18ef452179aeb21e70d5c"),
		msg:   mustHex("b526aef1a341cfe6e5c377ed4c222888eeb81f913a107110a867e009c1758f24"),
		proof: mustHex("36e6a88f5ef1bdce82d958a16321cf29b8fc7c80c7b7cc33011a94cbd2a601021d25c2d0cde5d08edfdcfe4ba8f9c4ac7b736e0f894c73eaf2f840bb7f7c81110fdd8e2f68ca94895b61b3ae9927f70f"),
		hash:  mustHex("f3399882966fc4588a161b0044457e3353ebf5f151bde6fe2109b44479bc8a63da3c96f588a1744f26abf8e7eca6ff89cad0c3f442c490c2d1688f11edfb4e45"),
	},
	{
		seed:  mustHex("fb2bbec1f50ea33a98b2e391b52c8333ba90a36a7ae878beb87d517d3a9d2992"),
		pk:    mustHex("d8fbaa8fedfb9fcc3a2ec322834686848c50c78b0b0c71a64c6b16c4595e490c"),
		msg:   mustHex("84768ddee659efeafdeb972b55143141bc23b6e333c70e8b68d29774ab09a548"),
		proof: mustHex("2a7244995529753d8a417a6999bd0cf86b526ecaa00c541f505347118859537a553c0bf8e8cf372d6fce23b1a4c3358f55c14e87b017b9ed4053370936cf2214b4c52eb36099cec4846d957924d44306"),
		hash:  mustHex("aca81edf9d6c5f46d31b05efd56e122391c345419937186b7d9e6101e25d94916de221c1fe743e7ccf557e6f071711baa90f60da79c2b4405ccb1b92750f246a"),
	},
}

func mustHex(s string) []byte {
	b, err := hex.DecodeString(s)
	if err != nil {
		panic(err)
	}
	return b
}

func TestVrfVerify(t *testing.T) {
	for i, v := range vrfTestVectors {
		out, err := VrfVerify(v.pk, v.proof, v.msg)
		if err != nil {
			t.Errorf("vector %d: valid proof rejected: %v", i, err)
			continue
		}
		if !bytes.Equal(out, v.hash) {
			t.Errorf("vector %d: output mismatch\n got  %x\n want %x", i, out, v.hash)
		}
	}
}

func TestVrfVerifyInvalid(t *testing.T) {
	v := vrfTestVectors[0]

	tamperedProof := append([]byte(nil), v.proof...)
	tamperedProof[10] ^= 1
	otherPk := append([]byte(nil), v.pk...)
	otherPk[5] ^= 1
	otherVectorPk := vrfTestVectors[1].pk
	xPubKey := append(append([]byte(nil), v.pk...), v.pk...)

	cases := []struct {
		name    string
		pk      []byte
		proof   []byte
		msg     []byte
		wantErr error
	}{
		{"tampered proof", v.pk, tamperedProof, v.msg, ErrVrfVerifyFailed},
		{"other msg", v.pk, v.proof, []byte("other message"), ErrVrfVerifyFailed},
		{"other pubkey", otherPk, v.proof, v.msg, ErrVrfVerifyFailed},
		{"pubkey of another vector", otherVectorPk, v.proof, v.msg, ErrVrfVerifyFailed},
		{"short proof", v.pk, v.proof[:79], v.msg, ErrInvalidVrfProof},
		{"long proof", v.pk, append(append([]byte(nil), v.proof...), 0), v.msg, ErrInvalidVrfProof},
		{"nil proof", v.pk, nil, v.msg, ErrInvalidVrfProof},
		{"short pubkey", v.pk[:31], v.proof, v.msg, ErrInvalidVrfPublicKey},
		{"extended pubkey", xPubKey, v.proof, v.msg, ErrInvalidVrfPublicKey},
		{"nil pubkey", nil, v.proof, v.msg, ErrInvalidVrfPublicKey},
	}

	for _, c := range cases {
		out, err := VrfVerify(c.pk, c.proof, c.msg)
		if err == nil {
			t.Errorf("%s: invalid proof accepted, out %x", c.name, out)
			continue
		}
		if !errors.Is(err, c.wantErr) {
			t.Errorf("%s: err = %v, want %v", c.name, err, c.wantErr)
		}
	}
}
