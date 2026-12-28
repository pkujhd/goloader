package link

import (
	"fmt"

	"github.com/pkujhd/goloader/constants"
	"github.com/pkujhd/goloader/obj"
	"github.com/pkujhd/goloader/objabi/reloctype"
)

const (
	maxExtraCodeSize_ADDRARM64        = 24
	maxExtraCodeSize_CALLARM64        = 16
	maxExtraCodeSize_ARM64_PCREL_LDST = 24
)

func (linker *Linker) relocateADRP(mCode []byte, loc *obj.Reloc, segment *segment, symAddr uintptr) (err error) {
	byteOrder := linker.Arch.ByteOrder
	offset := int64(symAddr) - ((int64(segment.codeBase) + int64(loc.Offset)) &^ 0xFFF)
	if loc.Type == reloctype.R_ARM64_GOTPCREL {
		offset = int64(alignof((segment.dataBase+segment.dataOff)-((segment.codeBase+loc.Offset)&^0xFFF), constants.PtrSize))
		putAddressAddOffset(byteOrder, segment.dataByte, &segment.dataOff, uint64(symAddr))
	}
	//overflow
	if offset >= 1<<32 || offset < -1<<32 {
		epilogueOffset := loc.Epilogue.Offset
		if symAddr < 0xFFFFFFFF && loc.Type == reloctype.R_ADDRARM64 {
			addr := byteOrder.Uint32(mCode)
			//low:	MOV reg imm
			low := uint32(0xD2800000)
			//high: MOVK reg imm LSL#16
			high := uint32(0xF2A00000)
			low = ((addr & 0x1F) | low) | ((uint32(symAddr) & 0xFFFF) << 5)
			high = ((addr & 0x1F) | high) | (uint32(symAddr) >> 16 << 5)
			byteOrder.PutUint64(mCode, uint64(low)|(uint64(high)<<32))
		} else {
			addr := byteOrder.Uint32(mCode)
			if loc.Type != reloctype.R_ADDRARM64 {
				addr = uint32(byteOrder.Uint64(mCode) >> 32)
			}
			blcode := byteOrder.Uint32(arm64BCode)
			blcode |= ((uint32(epilogueOffset) - uint32(loc.Offset)) >> 2) & 0x01FFFFFF
			if epilogueOffset-loc.Offset < 0 {
				blcode |= 0x02000000
			}
			byteOrder.PutUint32(mCode, blcode)
			//low: MOV reg imm
			llow := uint32(0xD2800000)
			//lhigh: MOVK reg imm LSL#16
			lhigh := uint32(0xF2A00000)
			//llow: MOVK reg imm LSL#32
			hlow := uint32(0xF2C00000)
			//lhigh: MOVK reg imm LSL#48
			hhigh := uint32(0xF2E00000)
			llow = ((addr & 0x1F) | llow) | ((uint32(symAddr) & 0xFFFF) << 5)
			lhigh = ((addr & 0x1F) | lhigh) | (uint32(symAddr) >> 16 << 5)
			putAddressAddOffset(byteOrder, segment.codeByte, &epilogueOffset, uint64(llow)|(uint64(lhigh)<<32))
			hlow = ((addr & 0x1F) | hlow) | uint32(((uint64(symAddr)>>32)&0xFFFF)<<5)
			hhigh = ((addr & 0x1F) | hhigh) | uint32((uint64(symAddr)>>48)<<5)
			putAddressAddOffset(byteOrder, segment.codeByte, &epilogueOffset, uint64(hlow)|(uint64(hhigh)<<32))
			if loc.Type != reloctype.R_ADDRARM64 {
				//LDR or STR
				ldrOrStr := (byteOrder.Uint32(mCode[4:]) & 0xFFFFFC00) | addr&0x1F | ((addr & 0x1F) << 5)
				byteOrder.PutUint32(segment.codeByte[epilogueOffset:], ldrOrStr)
				epilogueOffset += constants.Uint32Size
			}
			blcode = byteOrder.Uint32(arm64BCode)
			blcode |= ((uint32(loc.Offset) - uint32(epilogueOffset) + constants.PtrSize) >> 2) & 0x01FFFFFF
			if loc.Offset-epilogueOffset+constants.PtrSize < 0 {
				blcode |= 0x02000000
			}
			byteOrder.PutUint32(segment.codeByte[epilogueOffset:], blcode)
		}
	} else {
		// 2bit + 19bit + low(12bit) = 33bit
		low := (uint32((offset>>12)&3) << 29) | (uint32((offset>>12>>2)&0x7FFFF) << 5)
		high := uint32(0)
		switch loc.Type {
		case reloctype.R_ADDRARM64, reloctype.R_ARM64_PCREL_LDST8:
			high = uint32(offset&0xFFF) << 10
		case reloctype.R_ARM64_PCREL_LDST16:
			if offset&0x1 != 0 {
				err = fmt.Errorf("offset for 16-bit load/store has unaligned value 0x%x", offset&0xFFF)
			}
			high = (uint32(offset&0xFFF) >> 1) << 10
		case reloctype.R_ARM64_PCREL_LDST32:
			if offset&0x3 != 0 {
				err = fmt.Errorf("offset for 32-bit load/store has unaligned value 0x%x", offset&0xFFF)
			}
			high = (uint32(offset&0xFFF) >> 2) << 10
		case reloctype.R_ARM64_PCREL_LDST64, reloctype.R_ARM64_GOTPCREL:
			if offset&0x7 != 0 {
				err = fmt.Errorf("offset for 64-bit load/store has unaligned value 0x%x", offset&0xFFF)
			}
			high = (uint32(offset&0xFFF) >> 3) << 10
		}
		value := byteOrder.Uint64(mCode)
		value = (uint64(uint32(value>>32)|high) << 32) | uint64(uint32(value&0xFFFFFFFF)|low)
		byteOrder.PutUint64(mCode, value)
	}
	return err
}

func (linker *Linker) relocateCALLARM(addr uintptr, loc *obj.Reloc, segment *segment) {
	byteOrder := linker.Arch.ByteOrder
	add := loc.Add
	if loc.Type == reloctype.R_CALLARM {
		add = int(signext24(int64(loc.Add&0xFFFFFF)) * 4)
	}
	offset := (int(addr) + add - (segment.codeBase + loc.Offset)) / 4
	if isOverflowInt24(offset) {
		epilogueOffset := loc.Epilogue.Offset
		off := uint32(epilogueOffset-loc.Offset) / 4
		if loc.Type == reloctype.R_CALLARM {
			add = int(signext24(int64(loc.Add&0xFFFFFF)+2) * 4)
			off = uint32(epilogueOffset-loc.Offset-8) / 4
		}
		putUint24(segment.codeByte[loc.Offset:], off)
		if loc.Type == reloctype.R_CALLARM64 {
			copy(segment.codeByte[epilogueOffset:], arm64ReplaceCALLCode)
			epilogueOffset += len(arm64ReplaceCALLCode)
		} else {
			copy(segment.codeByte[epilogueOffset:], armReplaceCallCode)
			epilogueOffset += len(armReplaceCallCode)
		}
		putAddressAddOffset(byteOrder, segment.codeByte, &epilogueOffset, uint64(int(addr)+add))
	} else {
		val := byteOrder.Uint32(segment.codeByte[loc.Offset:])
		if loc.Type == reloctype.R_CALLARM {
			val |= uint32(offset) & 0x00FFFFFF
		} else {
			val |= uint32(offset) & 0x03FFFFFF
		}
		byteOrder.PutUint32(segment.codeByte[loc.Offset:], val)
	}
}
