package link

import (
	"encoding/binary"
	"fmt"

	"github.com/pkujhd/goloader/constants"
	"github.com/pkujhd/goloader/obj"
)

func (linker *Linker) relocatePCREL(symAddr uintptr, loc *obj.Reloc, segment *segment, relocByte []byte, addrBase int) (err error) {
	byteOrder := linker.Arch.ByteOrder
	offset := int(symAddr) - (addrBase + loc.Offset + loc.Size)
	if isOverflowInt32(offset) {
		epilogueOffset := loc.Epilogue.Offset
		switch obj.GetOpName(loc.Op) {
		case "LEA":
			relocByte[loc.Offset-2] = x86amd64MOVCode
			//not append epilogue for LEA, put the address into data segment.
			offset = (segment.dataBase + segment.dataOff) - (addrBase + loc.GetEnd())
			byteOrder.PutUint32(relocByte[loc.Offset:], uint32(offset))
			putAddressAddOffset(byteOrder, segment.dataByte, &segment.dataOff, uint64(symAddr))
		case "MOV", "MOVUPS", "MOVZ", "MOVZX", "MOVQ", "MOVSD_XMM", "MOVDQU":
			register := (relocByte[loc.Offset-1] >> 3) & 0x7
			copy(segment.codeByte[epilogueOffset:], x86amd64ReplaceMOVCode)
			if obj.IsExtraRegister(loc.Args[0]) {
				segment.codeByte[epilogueOffset] = 0x49
				segment.codeByte[epilogueOffset+10] = 0x4d
			}
			segment.codeByte[epilogueOffset+1] |= register
			segment.codeByte[epilogueOffset+12] |= register | (register << 3)
			putAddress(byteOrder, segment.codeByte[epilogueOffset+2:], uint64(symAddr))
			epilogueOffset += len(x86amd64ReplaceMOVCode)
			byteOrder.PutUint32(segment.codeByte[epilogueOffset-4:], uint32(loc.GetEnd()-epilogueOffset))
			fillCode(relocByte, loc, x86amd64JMPNCode, byteOrder, loc.Epilogue.Offset-loc.GetEnd())
		case "CMP", "CMPL":
			copy(segment.codeByte[epilogueOffset:], x86amd64ReplaceCMPCode)
			byteOrder.PutUint64(segment.codeByte[epilogueOffset+3:], uint64(symAddr))
			segment.codeByte[epilogueOffset+14] = relocByte[loc.Offset+loc.Size]
			epilogueOffset += len(x86amd64ReplaceCMPCode)
			byteOrder.PutUint32(segment.codeByte[epilogueOffset-4:], uint32(loc.GetEnd()-epilogueOffset))
			fillCode(relocByte, loc, x86amd64JMPNCode, byteOrder, loc.Epilogue.Offset-loc.GetEnd())
		case "JMP":
			byteOrder.PutUint32(relocByte[loc.Offset:], uint32(epilogueOffset-loc.GetEnd()))
			copy(segment.codeByte[epilogueOffset:], x86amd64JMPLCode)
			epilogueOffset += len(x86amd64JMPLCode)
			off := segment.dataBase + segment.dataOff - (segment.codeBase + epilogueOffset)
			byteOrder.PutUint32(segment.codeByte[epilogueOffset-4:], uint32(off))
			putAddressAddOffset(byteOrder, segment.dataByte, &segment.dataOff, uint64(symAddr))
		case "CALL":
			copy(segment.codeByte[epilogueOffset:], x86amd64ReplaceCALLCode)
			off := segment.dataBase + segment.dataOff - (segment.codeBase + epilogueOffset + len(x86amd64CALLCode))
			byteOrder.PutUint32(segment.codeByte[epilogueOffset+2:], uint32(off))
			epilogueOffset += len(x86amd64ReplaceCALLCode)
			putAddressAddOffset(byteOrder, segment.dataByte, &segment.dataOff, uint64(symAddr))
			byteOrder.PutUint32(segment.codeByte[epilogueOffset-4:], uint32(loc.GetEnd()-epilogueOffset))
			fillCode(relocByte, loc, x86amd64JMPNCode, byteOrder, loc.Epilogue.Offset-loc.GetEnd())
		default:
			return fmt.Errorf("do not support x86 opcode:%s(Inst:%x) for symbol %s on PCREL!\n", obj.GetOpName(loc.Op), loc.Text, loc.SymName)
		}
	} else {
		byteOrder.PutUint32(relocByte[loc.Offset:], uint32(offset))
	}
	return nil
}

func (linker *Linker) relocateCALL(symAddr uintptr, loc *obj.Reloc, segment *segment, relocByte []byte, addrBase int) error {
	byteOrder := linker.Arch.ByteOrder
	offset := int(symAddr) - (addrBase + loc.Offset + loc.Size)
	if isOverflowInt32(offset) {
		epilogueOffset := loc.Epilogue.Offset
		switch obj.GetOpName(loc.Op) {
		case "CALL":
			copy(segment.codeByte[epilogueOffset:], x86amd64ReplaceCALLCode)
			off := segment.dataBase + segment.dataOff - (segment.codeBase + epilogueOffset + len(x86amd64CALLCode))
			byteOrder.PutUint32(segment.codeByte[epilogueOffset+2:], uint32(off))
			putAddressAddOffset(byteOrder, segment.dataByte, &segment.dataOff, uint64(symAddr))
			epilogueOffset += len(x86amd64ReplaceCALLCode)
			off = addrBase + loc.GetEnd() - segment.codeBase - epilogueOffset
			byteOrder.PutUint32(segment.codeByte[epilogueOffset-4:], uint32(off))
			fillCode(relocByte, loc, x86amd64JMPNCode, byteOrder, loc.Epilogue.Offset-loc.GetEnd())
		case "JMP":
			copy(segment.codeByte[epilogueOffset:], x86amd64JMPLCode)
			epilogueOffset += len(x86amd64JMPLCode)
			off := segment.dataBase + segment.dataOff - (segment.codeBase + epilogueOffset)
			byteOrder.PutUint32(segment.codeByte[epilogueOffset-4:], uint32(off))
			putAddressAddOffset(byteOrder, segment.dataByte, &segment.dataOff, uint64(symAddr))
			byteOrder.PutUint32(relocByte[loc.Offset:], uint32(loc.Epilogue.Offset-loc.GetEnd()))
		default:
			return fmt.Errorf("do not support x86 opcode:%s(Inst:%x) for symbol %s on CALL!\n", obj.GetOpName(loc.Op), loc.Text, loc.SymName)
		}
	} else {
		byteOrder.PutUint32(relocByte[loc.Offset:], uint32(offset))
	}

	return nil
}

func fillCode(relocByte []byte, reloc *obj.Reloc, codes []byte, byteorder binary.ByteOrder, offset int) {
	if len(reloc.Text) < len(codes) {
		panic("not enough space for replace codes")
	}

	startPc := reloc.GetStart()
	for n := 0; n < len(reloc.Text)-len(codes); n++ {
		relocByte[startPc] = x86amd64NOPCode
		startPc++
	}
	copy(relocByte[startPc:], codes)
	byteorder.PutUint32(relocByte[reloc.GetEnd()-constants.Uint32Size:], uint32(offset))
}
