package utils

import (
	"encoding/hex"

	"github.com/btcsuite/btcd/btcutil/bech32"
)

func HexToBech32(hrp, hexa string) (string, error) {
	var (
		err       error
		dat       []byte
		converted []byte
	)
	dat, err = hex.DecodeString(hexa)
	if err != nil {
		return "", err
	}
	// convert 8-bit groups to 5-bit groups as needed by bech32.Encode
	converted, err = bech32.ConvertBits(dat, 8, 5, true)
	if err != nil {
		return "", err
	}
	return bech32.Encode(hrp, converted)
}

func HexToBech32OrDie(hrp, hexa string) string {
	encoded, err := HexToBech32(hrp, hexa)
	CheckErr(err)
	return encoded
}

func Bech32ToHex(be32 string) (string, error) {
	var (
		err       error
		data      []byte
		converted []byte
	)
	// data is returned as 5-bit groups, convert back to 8-bit groups.
	// DecodeNoLimit as the cardano-go bech32 did: the 90 chars limit of the bech32 spec
	// is too short for keys and extended keys (the stake_xvk is 119 chars).
	_, data, err = bech32.DecodeNoLimit(be32)
	if err != nil {
		return "", err
	}
	converted, err = bech32.ConvertBits(data, 5, 8, false)
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(converted), nil
}

func Bech32ToHexOrDie(be32 string) string {
	hexa, err := Bech32ToHex(be32)
	CheckErr(err)
	return hexa
}
