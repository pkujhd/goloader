package link

import (
	"fmt"

	"github.com/pkujhd/goloader/constants"
	"github.com/pkujhd/goloader/obj"
	"github.com/pkujhd/goloader/objabi/reloctype"
	"github.com/pkujhd/goloader/objabi/symkind"
	"github.com/pkujhd/goloader/objabi/tls"
)

const (
	maxExtraCodeSize_ADDRARM64        = 24
	maxExtraCodeSize_CALLARM64        = 16
	maxExtraCodeSize_ARM64_PCREL_LDST = 24
	maxExtraCodeSize_PCRELxMOV        = 18
	maxExtraCodeSize_PCRELxCMPL       = 22
	maxExtraCodeSize_PCRELxCALL       = 11
	maxExtraCodeSize_PCRELxJMP        = 6
	maxExtraCodeSize_CALL             = 11
)

func expandFunc(linker *Linker, objsym *obj.ObjSymbol, symbol *obj.Sym) {
	// Pessimistically pad the function text with extra bytes for any relocations which might add extra
	// instructions at the end in the case of a 32 bit overflow. These epilogue PCs need to be added to
	// the PCData, PCLine, PCFile, PCSP etc.
	for i, reloc := range objsym.Reloc {
		if reloc.Type == reloctype.R_GOTPCREL || reloc.Type == reloctype.R_TLS_IE {
			linker.ExtraData += constants.PtrSize
		}
		// on linux/amd64, mmap force return < 32bit address,
		// doesn't need to add extra instructions except relocate symbol is a string.
		// because string is dynamic allocate in a far address
		if !isMmapInLowAddress(linker.Arch.Name) || isStringTypeName(reloc.SymName) {
			epilogue := &(objsym.Reloc[i].Epilogue)
			epilogue.Offset = len(linker.Code) - symbol.Offset
			switch reloc.Type {
			case reloctype.R_ADDRARM64:
				epilogue.Size = maxExtraCodeSize_ADDRARM64
			case reloctype.R_CALLARM64:
				epilogue.Size = maxExtraCodeSize_CALLARM64
			case reloctype.R_ARM64_PCREL_LDST8, reloctype.R_ARM64_PCREL_LDST16, reloctype.R_ARM64_PCREL_LDST32, reloctype.R_ARM64_PCREL_LDST64:
				epilogue.Size = maxExtraCodeSize_ARM64_PCREL_LDST
			case reloctype.R_CALL:
				epilogue.Size = maxExtraCodeSize_CALL
				linker.ExtraData += constants.PtrSize
			case reloctype.R_PCREL:
				switch obj.GetOpName(reloc.Op) {
				case "LEA":
					linker.ExtraData += constants.PtrSize
				case "MOV", "MOVUPS", "MOVZ", "MOVZX", "MOVQ", "MOVSD_XMM", "MOVDQU":
					epilogue.Size = maxExtraCodeSize_PCRELxMOV
				case "CMP", "CMPL":
					epilogue.Size = maxExtraCodeSize_PCRELxCMPL
				case "CALL":
					epilogue.Size = maxExtraCodeSize_PCRELxCALL
					linker.ExtraData += constants.PtrSize
				case "JMP":
					epilogue.Size = maxExtraCodeSize_PCRELxJMP
					linker.ExtraData += constants.PtrSize
				default:
				}
			case reloctype.R_ARM64_GOTPCREL:
				linker.ExtraData += constants.PtrSize
			}

			if epilogue.Size > 0 {
				linker.Code = append(linker.Code, createArchNops(linker.Arch, epilogue.Size)...)
			}
		}
	}
}

func (linker *Linker) relocate(codeModule *CodeModule, symbolMap, symPtr map[string]uintptr) (err error) {
	segment := &codeModule.segment
	byteOrder := linker.Arch.ByteOrder
	tlsOffset := tls.GetTLSOffset(linker.Arch, linker.Arch.PtrSize)
	for _, symbol := range linker.SymMap {
		interfaceTypeMap := getUseInterfaceTypeMap(symbol)
		for _, loc := range symbol.Reloc {
			symAddr := symbolMap[loc.SymName]
			if isItabName(loc.SymName) && isUseInterfaceMethod(interfaceTypeMap, &loc) {
				if sym, ok := linker.SymMap[loc.SymName]; ok {
					symAddr = uintptr(sym.Offset + segment.dataBase)
				}
			}
			relocByte := segment.dataByte
			addrBase := segment.dataBase
			if symkind.IsText(symbol.Kind) {
				addrBase = segment.codeBase
				relocByte = segment.codeByte
			}

			if symAddr != constants.InvalidHandleValue {
				symAddr = uintptr(int(symAddr) + loc.Add)
				switch loc.Type {
				case reloctype.R_TLS_LE:
					byteOrder.PutUint32(relocByte[loc.Offset:], uint32(tlsOffset))
				case reloctype.R_TLS_IE:
					offset := uint32(segment.dataBase + segment.dataOff - (addrBase + loc.GetEnd()))
					byteOrder.PutUint32(relocByte[loc.Offset:], offset)
					putAddressAddOffset(byteOrder, segment.dataByte, &segment.dataOff, uint64(tlsOffset))
				case reloctype.R_CALL, reloctype.R_CALL | reloctype.R_WEAK:
					err = linker.relocateCALL(symAddr, &loc, segment, relocByte, addrBase)
				case reloctype.R_PCREL:
					err = linker.relocatePCREL(symAddr, &loc, segment, relocByte, addrBase)
				case reloctype.R_CALLARM, reloctype.R_CALLARM64, reloctype.R_CALLARM64 | reloctype.R_WEAK:
					linker.relocateCALLARM(symbolMap[loc.SymName], &loc, segment)
				case reloctype.R_ADDRARM64, reloctype.R_ARM64_GOTPCREL,
					reloctype.R_ARM64_PCREL_LDST8, reloctype.R_ARM64_PCREL_LDST16,
					reloctype.R_ARM64_PCREL_LDST32, reloctype.R_ARM64_PCREL_LDST64:
					if !symkind.IsText(symbol.Kind) {
						return fmt.Errorf("impossible!Sym:%s locate not in code segment!\n", loc.SymName)
					}
					err = linker.relocateADRP(relocByte[loc.Offset:], &loc, segment, symAddr)
				case reloctype.R_ADDR, reloctype.R_WEAKADDR:
					putAddress(byteOrder, relocByte[loc.Offset:], uint64(symAddr))
				case reloctype.R_CALLIND:
					//nothing todo
				case reloctype.R_ADDROFF,
					reloctype.R_WEAKADDROFF,
					reloctype.R_METHODOFF:
					if sym, ok := linker.SymMap[loc.SymName]; ok && sym.Offset != constants.InvalidOffset {
						offset := sym.Offset + loc.Add
						if symkind.IsROData(sym.Kind) || symkind.IsNoPtrData(sym.Kind) {
							offset -= codeModule.dataLen
						}
						byteOrder.PutUint32(relocByte[loc.Offset:], uint32(offset))
					} else {
						return fmt.Errorf("symName:%s relocateType:%s, symbol is not exist!\n", loc.SymName, reloctype.RelocTypeString(loc.Type))
					}
				case reloctype.R_GOTPCREL:
					offset := uint32(segment.dataBase + segment.dataOff - (addrBase + loc.GetEnd()))
					byteOrder.PutUint32(relocByte[loc.Offset:], offset)
					putAddressAddOffset(byteOrder, segment.dataByte, &segment.dataOff, uint64(symAddr))
				case reloctype.R_USETYPE,
					reloctype.R_USEIFACE,
					reloctype.R_USEIFACEMETHOD,
					reloctype.R_ADDRCUOFF,
					reloctype.R_INITORDER,
					reloctype.R_USENAMEDMETHOD:
					//nothing todo
				case reloctype.R_KEEP:
					//nothing todo
				default:
					err = fmt.Errorf("unknown reloc type:%s sym:%s", reloctype.RelocTypeString(loc.Type), loc.SymName)
				}
			}
			if err != nil {
				return err
			}
		}
	}
	return err
}

func getUseInterfaceTypeMap(symbol *obj.Sym) map[string]int {
	typMap := make(map[string]int)
	for _, l := range symbol.Reloc {
		if l.Type == reloctype.R_USEIFACE || l.Type == reloctype.R_USEIFACEMETHOD {
			typMap[l.SymName] = 0x1
		}
	}
	return typMap
}

func isUseInterfaceMethod(typMap map[string]int, reloc *obj.Reloc) bool {
	interTypeName, typeName := getTypeNameByItab(reloc.SymName)
	_, interExist := typMap[interTypeName]
	_, typExist := typMap[typeName]
	return interExist && typExist
}
