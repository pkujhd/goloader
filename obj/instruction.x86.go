//go:build 386 || amd64
// +build 386 amd64

package obj

import (
	"cmd/objfile/sys"
	"fmt"
	"regexp"
	"strconv"

	_ "unsafe"
)

//see:src/cmd/vendor/golang.org/x/arch/x86/x86asm
type Op uint32

// Prefixes is an array of prefixes associated with a single instruction.
// The prefixes are listed in the same order as found in the instruction:
// each prefix byte corresponds to one slot in the array. The first zero
// in the array marks the end of the prefixes.
type Prefixes [14]Prefix

// A Prefix represents an Intel instruction prefix.
// The low 8 bits are the actual prefix byte encoding,
// and the top 8 bits contain distinguishing bits and metadata.
type Prefix uint16

// An Arg is a single instruction argument,
// one of these types: Reg, Mem, Imm, Rel.
type Arg interface {
	String() string
	isArg()
}

// These patterns are compiled once at init: both helpers run for every
// relocated instruction, so recompiling per call was pure overhead.
var (
	registerPattern    = regexp.MustCompile(`R(\d+)`)
	xmmRegisterPattern = regexp.MustCompile(`X(\d+)`)
)

func (op Op) String() string { return OpString(op) }

func MarkReloc(text []byte, relocs []Reloc, offset int, archName string) {
	pc := 0
	relocId := 0
	arch := 32
	if archName == sys.ArchAMD64.Name {
		arch = 64
	}
	relocsLen := len(relocs)
	if relocsLen == 0 {
		return
	}
	textLen := len(text)
	for textLen != pc && relocId < relocsLen {
		inst, err := Decode(text[pc:], arch)
		if err != nil || inst.Len == 0 || inst.Op == 0 {
			pc = pc + 1
		} else {
			for relocId < relocsLen && relocs[relocId].Offset >= pc && relocs[relocId].Offset < pc+inst.Len {
				relocs[relocId].Op = uint(inst.Op)
				relocs[relocId].MemBytes = inst.MemBytes
				relocs[relocId].Text = text[pc : pc+inst.Len]
				relocs[relocId].Start = pc + offset
				relocs[relocId].End = pc + offset + inst.Len
				for _, arg := range inst.Args {
					if arg != nil {
						relocs[relocId].Args = append(relocs[relocId].Args, arg.String())
					}
				}
				relocId++
			}
			pc = pc + inst.Len
		}
	}
}

func GetOpName(op uint) string {
	return Op(op).String()
}

func DumpCode(text []byte, archName string) {
	pc := 0
	textLen := len(text)
	arch := 32
	if archName == sys.ArchAMD64.Name {
		arch = 64
	}
	for textLen != pc {
		inst, err := Decode(text[pc:], arch)
		if err != nil {
			fmt.Println("x86asm.Decode failed")
		}
		fmt.Println(inst)
		pc = pc + inst.Len
	}
}

func IsExtraRegister(regName string) bool {
	registerMatch := registerPattern.FindStringSubmatch(regName)
	if len(registerMatch) > 1 {
		index, _ := strconv.Atoi(registerMatch[1])
		if index >= 8 && index <= 15 {
			return true
		}
	}
	return false
}

func IsExtraXmmRegister(regName string) bool {
	registerMatch := xmmRegisterPattern.FindStringSubmatch(regName)
	if len(registerMatch) > 1 {
		index, _ := strconv.Atoi(registerMatch[1])
		if index >= 8 && index <= 15 {
			return true
		}
	}
	return false
}
