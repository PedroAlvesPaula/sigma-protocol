package files

import (
	"bufio"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
)

// Guarda os dois hashes para o log mostrar o que chegou de fato.
type HashMismatchError struct {
	Want, Got [sha256.Size]byte
}

func (e *HashMismatchError) Error() string {
	return fmt.Sprintf("files: hash divergente: original %x, recebido %x", e.Want, e.Got)
}

// Grava num temporario e so renomeia para o nome final depois de conferir o
// SHA-256: ninguem ve um arquivo pela metade ou corrompido no catalogo.
// O hash e calculado durante a escrita para nao reler o arquivo no final,
// o que exige receber os blocos em ordem (o receptor so entrega o prefixo
// contiguo).
type Sink struct {
	cat  *Catalog
	name string
	tmp  string
	size int64
	want [sha256.Size]byte

	f       *os.File
	bw      *bufio.Writer
	h       hash.Hash
	w       io.Writer
	written int64
	got     [sha256.Size]byte
	done    bool
}

var _ io.Writer = (*Sink)(nil)

// Upload nunca sobrescreve: evita que um cliente apague arquivo de outro.
func (c *Catalog) NewSink(name string, size int64, want [sha256.Size]byte) (*Sink, error) {
	if err := ValidateName(name); err != nil {
		return nil, err
	}
	if size < 0 || size > MaxFileSize {
		return nil, fmt.Errorf("%w: %d bytes", ErrTooLarge, size)
	}
	if ok, err := c.exists(name); err != nil {
		return nil, err
	} else if ok {
		return nil, fmt.Errorf("%w: %q", ErrExists, name)
	}

	var rnd [8]byte
	rand.Read(rnd[:])
	tmp := tmpPrefix + hex.EncodeToString(rnd[:])
	f, err := c.root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return nil, fmt.Errorf("files: criando temporario: %w", err)
	}
	s := &Sink{cat: c, name: name, tmp: tmp, size: size, want: want, f: f,
		bw: bufio.NewWriterSize(f, 256<<10), h: sha256.New()}
	s.w = io.MultiWriter(s.bw, s.h)
	return s, nil
}

func (s *Sink) Name() string { return s.name }

func (s *Sink) Written() int64 { return s.written }

func (s *Sink) Write(p []byte) (int, error) {
	if s.done {
		return 0, os.ErrClosed
	}
	if s.written+int64(len(p)) > s.size {
		return 0, fmt.Errorf("%w: mais de %d bytes", ErrSizeMismatch, s.size)
	}
	n, err := s.w.Write(p)
	s.written += int64(n)
	return n, err
}

// Sync antes do rename: se a maquina cair, o nome final nunca aponta para
// dados que nao chegaram ao disco.
func (s *Sink) Commit() error {
	if s.done {
		return os.ErrClosed
	}
	s.done = true
	err := s.finish()
	if err != nil {
		s.f.Close()
		s.cat.root.Remove(s.tmp)
	}
	return err
}

func (s *Sink) finish() error {
	s.h.Sum(s.got[:0])
	if s.written != s.size {
		return fmt.Errorf("%w: recebidos %d de %d bytes", ErrSizeMismatch, s.written, s.size)
	}
	if s.got != s.want {
		return &HashMismatchError{Want: s.want, Got: s.got}
	}
	if err := s.bw.Flush(); err != nil {
		return err
	}
	if err := s.f.Sync(); err != nil {
		return err
	}
	if err := s.f.Close(); err != nil {
		return err
	}
	// Outro upload com o mesmo nome pode ter terminado enquanto este
	// transferia, e o rename sobrescreveria sem avisar.
	if ok, err := s.cat.exists(s.name); err != nil {
		return err
	} else if ok {
		return fmt.Errorf("%w: %q", ErrExists, s.name)
	}
	return s.cat.root.Rename(s.tmp, s.name)
}

// Idempotente e no-op apos Commit, para poder ficar num defer.
func (s *Sink) Abort() error {
	if s.done {
		return nil
	}
	s.done = true
	s.f.Close()
	return s.cat.root.Remove(s.tmp)
}

// Preenchido por Commit mesmo quando o hash nao confere.
func (s *Sink) Received() [sha256.Size]byte { return s.got }

func IsHashMismatch(err error) (*HashMismatchError, bool) {
	var e *HashMismatchError
	ok := errors.As(err, &e)
	return e, ok
}
