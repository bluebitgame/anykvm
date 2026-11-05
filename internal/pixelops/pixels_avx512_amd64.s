#include "textflag.h"

// AVX-512F/BW only, entered after x/sys/cpu checks OS extended-state support.
// All memory accesses are complete groups or scalar tails; packing stores
// exactly 48 bytes for each 64-byte input group, including unaligned buffers.
TEXT ·runByteAVX512(SB), NOSPLIT, $0-32
	MOVQ p_base+0(FP), SI
	MOVQ p_len+8(FP), CX
	XORQ R8, R8
	TESTQ CX, CX
	JE byte512_done
	MOVQ $-1, AX
	KMOVQ AX, K2
	MOVBLZX (SI), BX
	VPBROADCASTB BX, K2, Z2
byte512_vector:
	CMPQ CX, $64
	JB byte512_tail
	VMOVDQU64 (SI), K2, Z0
	VPCMPEQB Z2, Z0, K2, K1
	KMOVQ K1, DX
	CMPQ DX, $-1
	JNE byte512_partial
	ADDQ $64, SI
	ADDQ $64, R8
	SUBQ $64, CX
	JMP byte512_vector
byte512_partial:
	NOTQ DX
	BSFQ DX, AX
	ADDQ AX, R8
	JMP byte512_done
byte512_tail:
	TESTQ CX, CX
	JE byte512_done
	MOVBLZX (SI), AX
	CMPL AX, BX
	JNE byte512_done
	INCQ SI
	INCQ R8
	DECQ CX
	JMP byte512_tail
byte512_done:
	VZEROUPPER
	MOVQ R8, ret+24(FP)
	RET

TEXT ·equalBlockAVX512(SB), NOSPLIT, $0-73
	MOVQ a_base+0(FP), SI
	MOVQ b_base+24(FP), DI
	MOVQ stride+48(FP), R8
	MOVQ width+56(FP), R9
	MOVQ height+64(FP), R10
	MOVQ $-1, AX
	KMOVQ AX, K2
	VPXORD Z7, Z7, K2, Z7
	TESTQ R10, R10
	JE eq512_true
eq512_row:
	MOVQ SI, R11
	MOVQ DI, R12
	MOVQ R9, CX
eq512_vector:
	CMPQ CX, $16
	JB eq512_tail
	VMOVDQU64 (SI), K2, Z0
	VPXORD (DI), Z0, K2, Z0
	VPSLLD $8, Z0, K2, Z0
	VPCMPEQD Z7, Z0, K2, K1
	KMOVW K1, AX
	CMPL AX, $65535
	JNE eq512_false
	ADDQ $64, SI
	ADDQ $64, DI
	SUBQ $16, CX
	JMP eq512_vector
eq512_tail:
	TESTQ CX, CX
	JE eq512_next
	MOVL (SI), AX
	XORL (DI), AX
	ANDL $0xffffff, AX
	JNE eq512_false
	ADDQ $4, SI
	ADDQ $4, DI
	DECQ CX
	JMP eq512_tail
eq512_next:
	LEAQ (R11)(R8*1), SI
	LEAQ (R12)(R8*1), DI
	DECQ R10
	JNE eq512_row
eq512_true:
	VZEROUPPER
	MOVB $1, ret+72(FP)
	RET
eq512_false:
	VZEROUPPER
	MOVB $0, ret+72(FP)
	RET

TEXT ·runBGRAVX512(SB), NOSPLIT, $0-32
	MOVQ pixels_base+0(FP), SI
	MOVQ pixels_len+8(FP), CX
	SHRQ $2, CX
	XORQ R8, R8
	TESTQ CX, CX
	JE run512_done
	MOVQ $-1, AX
	KMOVQ AX, K2
	MOVL (SI), BX
	ANDL $0xffffff, BX
	MOVL BX, AX
	SHLL $8, AX
	VPBROADCASTD AX, K2, Z2
run512_vector:
	CMPQ CX, $16
	JB run512_tail
	VMOVDQU64 (SI), K2, Z0
	VPSLLD $8, Z0, K2, Z0
	VPCMPEQD Z2, Z0, K2, K1
	KMOVW K1, DX
	CMPL DX, $65535
	JNE run512_partial
	ADDQ $64, SI
	ADDQ $16, R8
	SUBQ $16, CX
	JMP run512_vector
run512_partial:
	XORL $65535, DX
	BSFL DX, AX
	ADDQ AX, R8
	JMP run512_done
run512_tail:
	TESTQ CX, CX
	JE run512_done
	MOVL (SI), AX
	ANDL $0xffffff, AX
	CMPL AX, BX
	JNE run512_done
	ADDQ $4, SI
	INCQ R8
	DECQ CX
	JMP run512_tail
run512_done:
	VZEROUPPER
	MOVQ R8, ret+24(FP)
	RET

DATA ·packShuffle512+0(SB)/8, $0x0908060504020100
DATA ·packShuffle512+8(SB)/8, $0x808080800e0d0c0a
DATA ·packShuffle512+16(SB)/8, $0x0908060504020100
DATA ·packShuffle512+24(SB)/8, $0x808080800e0d0c0a
DATA ·packShuffle512+32(SB)/8, $0x0908060504020100
DATA ·packShuffle512+40(SB)/8, $0x808080800e0d0c0a
DATA ·packShuffle512+48(SB)/8, $0x0908060504020100
DATA ·packShuffle512+56(SB)/8, $0x808080800e0d0c0a
GLOBL ·packShuffle512(SB), RODATA|NOPTR, $64
DATA ·packDwords512+0(SB)/8, $0x0000000100000000
DATA ·packDwords512+8(SB)/8, $0x0000000400000002
DATA ·packDwords512+16(SB)/8, $0x0000000600000005
DATA ·packDwords512+24(SB)/8, $0x0000000900000008
DATA ·packDwords512+32(SB)/8, $0x0000000c0000000a
DATA ·packDwords512+40(SB)/8, $0x0000000e0000000d
DATA ·packDwords512+48(SB)/8, $0
DATA ·packDwords512+56(SB)/8, $0
GLOBL ·packDwords512(SB), RODATA|NOPTR, $64

TEXT ·packBGRAVX512(SB), NOSPLIT, $0-48
	MOVQ dst_base+0(FP), DI
	MOVQ src_base+24(FP), SI
	MOVQ src_len+32(FP), CX
	SHRQ $2, CX
	MOVQ $-1, AX
	KMOVQ AX, K2
	MOVQ $0x0000ffffffffffff, AX
	KMOVQ AX, K3
	VMOVDQU64 ·packShuffle512(SB), K2, Z4
	VMOVDQU64 ·packDwords512(SB), K2, Z5
pack512_vector:
	CMPQ CX, $16
	JB pack512_tail
	VMOVDQU64 (SI), K2, Z0
	VPSHUFB Z4, Z0, K2, Z0
	VPERMD Z0, Z5, K2, Z0
	VMOVDQU8 Z0, K3, (DI)
	ADDQ $64, SI
	ADDQ $48, DI
	SUBQ $16, CX
	JMP pack512_vector
pack512_tail:
	TESTQ CX, CX
	JE pack512_done
	MOVW (SI), AX
	MOVW AX, (DI)
	MOVB 2(SI), AX
	MOVB AX, 2(DI)
	ADDQ $4, SI
	ADDQ $3, DI
	DECQ CX
	JMP pack512_tail
pack512_done:
	VZEROUPPER
	RET
