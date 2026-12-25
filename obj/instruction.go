//go:build !(386 || amd64)
// +build !386,!amd64

package obj

import (
	"github.com/pkujhd/goloader/constants"
)

func MarkReloc(text []byte, relocs []Reloc, offset int, archName string) {
}

func GetOpName(op uint) string {
	return constants.EmptyString
}

func IsExtraRegister(regName string) bool {
	return false
}

func IsExtraXmmRegister(regName string) bool {
	return false
}

func AddInstLinkName(symPtr map[string]uintptr) {

}
