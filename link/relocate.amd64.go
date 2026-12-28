package link

import (
	"encoding/binary"
	"fmt"

	"github.com/pkujhd/goloader/constants"
	"github.com/pkujhd/goloader/obj"
)

// amd64RegKind selects how the register number of the original instruction is
// written into the trampoline.
type amd64RegKind uint8

const (
	// amd64RegNone: the trampoline has no register field to rewrite.
	amd64RegNone amd64RegKind = iota
	// amd64RegGPR: the destination GPR of the original load is reused as the
	// address holder (MOVABS R,addr ; load R,[R]). The register number goes into
	// the MOVABS opcode and into BOTH the reg and rm fields of the load's ModRM.
	amd64RegGPR
	// amd64RegGPROperand: a GPR operand that keeps its own value (ADD R,[RAX]).
	// The address lives in a separate scratch register named by
	// amd64RelocateConfig.scratchReg, so only the reg field of ModRM is rewritten
	// and there is no MOVABS in the trampoline.
	amd64RegGPROperand
	// amd64RegXMM: the destination XMM register of the original SSE load. RAX
	// holds the address and is saved/restored around it, so only the reg field
	// of the load's ModRM is rewritten.
	amd64RegXMM
)

// amd64RegPatch records where in the trampoline the register field lives. Every
// field is a byte index into amd64RelocateConfig.code, so the offsets sit next to
// the template they describe instead of inside a patcher.
type amd64RegPatch struct {
	kind amd64RegKind
	// movAbsOp is the MOVABS opcode byte (0xB8+r). GPR only.
	movAbsOp int
	// movAbsREX is the REX prefix of MOVABS, set to 0x49 (W|B) for R8..R15.
	// GPR only.
	movAbsREX int
	// opREX is the byte index of the operand instruction's REX prefix, or -1 when
	// there is none to rewrite.
	opREX int
	// extraREX is the value written at opREX when the register is extended:
	//   0x4D (W|R|B) GPR load that also becomes its own address base,
	//   0x4C (W|R)   GPR operand that keeps its value,
	//   0x44 (R)     XMM.
	extraREX byte
	// modRM is the ModRM byte of the load that receives the register number.
	modRM int
}

type amd64RelocateConfig struct {
	// code is the trampoline template copied into the relocation epilogue.
	code []byte
	// reg declares which register of the trampoline must be rewritten with the
	// register encoded in the original instruction. amd64RegNone when the
	// trampoline has no register field.
	reg amd64RegPatch
	// scratchReg names the register the trampoline loads the target address into.
	// When the original instruction also writes that register, patching would
	// clobber the operand, so the relocation is rejected instead of miscompiled.
	// Empty when the trampoline keeps the address elsewhere.
	scratchReg string
	// relocate need jump back
	jumpBack       bool
	relocateOffset int
}

const invalidOffset = -1

var (
	amd64LEAConfig = amd64RelocateConfig{
		relocateOffset: invalidOffset,
	}
	// MOV/MOVQ: modify the destination GPR of the original load.
	amd64MOVConfig = amd64RelocateConfig{
		code:     x86amd64ReplaceCode["MOV"],
		reg:      amd64RegPatch{kind: amd64RegGPR, movAbsOp: 1, movAbsREX: 0, opREX: 10, extraREX: 0x4D, modRM: 12},
		jumpBack: true, relocateOffset: 2,
	}
	// MOVZX/MOVZ: same GPR, but the load is 4 bytes (0F B6/B7) so ModRM sits at 13.
	amd64MOVZXConfig = amd64RelocateConfig{
		code:     x86amd64ReplaceCode["MOVZX"],
		reg:      amd64RegPatch{kind: amd64RegGPR, movAbsOp: 1, movAbsREX: 0, opREX: 10, extraREX: 0x4D, modRM: 13},
		jumpBack: true, relocateOffset: 2,
	}
	// MOVSD_XMM/MOVDQU/MULSD: modify the destination XMM register; they share the
	// F2/F3-prefixed layout (REX at 12, ModRM at 15).
	amd64MOVSDConfig = amd64RelocateConfig{
		code:     x86amd64ReplaceCode["MOVSD"],
		reg:      amd64RegPatch{kind: amd64RegXMM, opREX: 12, extraREX: 0x44, modRM: 15},
		jumpBack: true, relocateOffset: 3,
	}
	amd64MOVDQUConfig = amd64RelocateConfig{
		code:     x86amd64ReplaceCode["MOVDQU"],
		reg:      amd64RegPatch{kind: amd64RegXMM, opREX: 12, extraREX: 0x44, modRM: 15},
		jumpBack: true, relocateOffset: 3,
	}
	amd64MULSDConfig = amd64RelocateConfig{
		code:     x86amd64ReplaceCode["MULSD"],
		reg:      amd64RegPatch{kind: amd64RegXMM, opREX: 12, extraREX: 0x44, modRM: 15},
		jumpBack: true, relocateOffset: 3,
	}
	// MOVUPS has no mandatory prefix, so REX/ModRM sit one byte earlier.
	amd64MOVUPSConfig = amd64RelocateConfig{
		code:     x86amd64ReplaceCode["MOVUPS"],
		reg:      amd64RegPatch{kind: amd64RegXMM, opREX: 11, extraREX: 0x44, modRM: 14},
		jumpBack: true, relocateOffset: 3,
	}
	// ADD: the operand keeps its own value, so the template loads the address into
	// the RAX scratch and only ModRM.reg carries the register (ModRM.rm stays
	// 000 = [RAX]). R8..R15 therefore need REX.R, not REX.B.
	amd64ADDConfig = amd64RelocateConfig{
		code:       x86amd64ReplaceCode["ADD"],
		reg:        amd64RegPatch{kind: amd64RegGPROperand, opREX: 11, extraREX: 0x4C, modRM: 13},
		scratchReg: "RAX",
		jumpBack:   true, relocateOffset: 3,
	}
	amd64CMPConfig = amd64RelocateConfig{
		code: x86amd64ReplaceCode["CMP"], jumpBack: true, relocateOffset: 3,
	}
	amd64JMPConfig = amd64RelocateConfig{
		code: x86amd64ReplaceCode["JMPL"], relocateOffset: invalidOffset,
	}
	amd64CALLConfig = amd64RelocateConfig{
		code: x86amd64ReplaceCode["CALL"], jumpBack: true, relocateOffset: invalidOffset,
	}
)

// MOVQ/MOVZ/CMPL are alternate spellings of the same instruction emitted by
// different toolchain versions; they share the trampoline of their canonical op.
var amd64RelocateConfigs = map[string]amd64RelocateConfig{
	"LEA":       amd64LEAConfig,
	"MOV":       amd64MOVConfig,
	"MOVQ":      amd64MOVConfig,
	"MOVZX":     amd64MOVZXConfig,
	"MOVZ":      amd64MOVZXConfig,
	"MOVSD_XMM": amd64MOVSDConfig,
	"MOVDQU":    amd64MOVDQUConfig,
	"MOVUPS":    amd64MOVUPSConfig,
	"MULSD":     amd64MULSDConfig,
	"ADD":       amd64ADDConfig,
	"CMP":       amd64CMPConfig,
	"CMPL":      amd64CMPConfig,
	"JMP":       amd64JMPConfig,
	"CALL":      amd64CALLConfig,
}

// amd64PatchRegister rewrites the register field of a copied trampoline, and
// rejects relocations whose operand collides with the address scratch register.
func amd64PatchRegister(relocByte []byte, reloc *obj.Reloc, code []byte, conf amd64RelocateConfig) error {
	reg := conf.reg
	if reg.kind == amd64RegNone {
		return nil
	}
	register := (relocByte[reloc.Offset-1] >> 3) & 0x7
	switch reg.kind {
	case amd64RegGPR:
		if obj.IsExtraRegister(reloc.Args[0]) {
			code[reg.movAbsREX] = 0x49 // REX.W|B -> MOVABS R8..R15
			code[reg.opREX] = reg.extraREX
		}
		code[reg.movAbsOp] |= register
		code[reg.modRM] |= register | (register << 3)
	case amd64RegGPROperand:
		// The trampoline holds the address in scratchReg; if the instruction also
		// writes that register, one of the two would be corrupted.
		if conf.scratchReg != "" && len(reloc.Args) > 0 && reloc.Args[0] == conf.scratchReg {
			return fmt.Errorf("x86 opcode:%s(Inst:%x) for symbol %s: operand %s is the trampoline scratch register\n",
				obj.GetOpName(reloc.Op), reloc.Text, reloc.SymName, conf.scratchReg)
		}
		if obj.IsExtraRegister(reloc.Args[0]) {
			code[reg.opREX] = reg.extraREX
		}
		code[reg.modRM] |= register << 3
	case amd64RegXMM:
		if obj.IsExtraXmmRegister(reloc.Args[0]) {
			code[reg.opREX] = reg.extraREX
		}
		code[reg.modRM] |= register << 3
	}
	return nil
}

func (linker *Linker) relocateAMD64(symAddr uintptr, loc *obj.Reloc, segment *segment, relocByte []byte) (err error) {
	byteOrder := linker.Arch.ByteOrder
	offset := int(symAddr) - (segment.codeBase + loc.Offset + loc.Size)
	if !isOverflowInt32(offset) {
		byteOrder.PutUint32(relocByte[loc.Offset:], uint32(offset))
		return nil
	}

	opName := obj.GetOpName(loc.Op)
	conf, ok := amd64RelocateConfigs[opName]
	if !ok {
		return fmt.Errorf("do not support x86 opcode:%s(Inst:%x) for symbol %s on PCREL!\n", opName, loc.Text, loc.SymName)
	}

	//copy epilogue code
	start := loc.Epilogue.Offset
	end := start + len(conf.code)
	epilogueCode := segment.codeByte[start:end]
	copy(epilogueCode, conf.code)
	if err = amd64PatchRegister(relocByte, loc, epilogueCode, conf); err == nil {
		switch opName {
		case "LEA":
			offset = segment.dataBase + segment.dataOff - (segment.codeBase + loc.GetEnd())
			relocByte[loc.Offset-2] = x86amd64MOVCode
			//not append epilogue for LEA, put the address into data segment.
			byteOrder.PutUint32(relocByte[loc.Offset:], uint32(offset))
		case "MOVZ", "MOVZX":
			if loc.MemBytes > 2 {
				return fmt.Errorf("not support movezx with double word")
			} else if loc.MemBytes == 2 {
				epilogueCode[12] = 0xB7
			}
		case "CMP", "CMPL":
			epilogueCode[14] = relocByte[loc.Offset+loc.Size]
		case "JMP":
			byteOrder.PutUint32(relocByte[loc.Offset:], uint32(loc.Epilogue.Offset-loc.GetEnd()))
			offset = segment.dataBase + segment.dataOff - (segment.codeBase + loc.Epilogue.Offset + len(epilogueCode))
			byteOrder.PutUint32(epilogueCode[len(epilogueCode)-constants.Uint32Size:], uint32(offset))
		case "CALL":
			offset = segment.dataBase + segment.dataOff - (segment.codeBase + loc.Epilogue.Offset + len(epilogueCode) - len(x86amd64JMPNCode))
			byteOrder.PutUint32(epilogueCode[2:], uint32(offset))
		}

		// fill in target address, if relocate offset < 0, fill target address in data segment.
		// else fill in target address in epilogue code
		if conf.relocateOffset != invalidOffset {
			byteOrder.PutUint64(epilogueCode[conf.relocateOffset:], uint64(symAddr))
		} else {
			putAddressAddOffset(byteOrder, segment.dataByte, &segment.dataOff, uint64(symAddr))
		}

		if conf.jumpBack {
			byteOrder.PutUint32(segment.codeByte[end-constants.Uint32Size:], uint32(loc.GetEnd()-end))
			fillCode(relocByte, loc, x86amd64JMPNCode, byteOrder, loc.Epilogue.Offset-loc.GetEnd())
		}
	}
	return err
}

func fillCode(relocByte []byte, reloc *obj.Reloc, codes []byte, byteOrder binary.ByteOrder, offset int) {
	if len(reloc.Text) < len(codes) {
		panic("not enough space for replace codes")
	}

	startPc := reloc.GetStart()
	for n := 0; n < len(reloc.Text)-len(codes); n++ {
		relocByte[startPc] = x86amd64NOPCode
		startPc++
	}
	copy(relocByte[startPc:], codes)
	byteOrder.PutUint32(relocByte[reloc.GetEnd()-constants.Uint32Size:], uint32(offset))
}
