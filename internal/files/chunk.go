// Package files cuida de tudo que envolve o arquivo em si (nome, tamanho,
// SHA-256, disco). O transporte so move bytes entre um io.ReaderAt e um
// io.Writer, assim ele pode ser testado sem tocar no sistema de arquivos.
package files

import "github.com/PedroAlvesPaula/sigma-protocol/internal/wire"

// Um bloco por DATA, sem fragmentar: perder um datagrama custa um bloco so.
const BlockSize = wire.MaxPayload

// Limitado para o Sequence (uint32) nunca dar a volta; assim o transporte nao
// precisa de aritmetica modular nos numeros de sequencia.
const MaxFileSize int64 = (1<<32 - 1) * BlockSize

func NumBlocks(size int64) uint32 {
	if size <= 0 {
		return 0
	}
	return uint32((size + BlockSize - 1) / BlockSize)
}

func BlockRange(i uint32, size int64) (off int64, n int) {
	off = int64(i) * BlockSize
	if off >= size {
		return off, 0
	}
	return off, int(min(BlockSize, size-off))
}
