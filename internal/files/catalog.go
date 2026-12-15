package files

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// Em bytes, nao em caracteres: e o limite da maioria dos sistemas de arquivos.
const MaxNameLen = 255

// Comeca com "." porque nomes com ponto inicial ficam fora do catalogo: um
// upload em andamento nunca aparece no LIST nem pode ser baixado.
const tmpPrefix = ".sigma-tmp-"

// Cada erro mapeia para um codigo de ERROR do protocolo (proto.CodeFor).
var (
	ErrInvalidName  = errors.New("files: nome de arquivo invalido")
	ErrNotFound     = errors.New("files: arquivo nao encontrado")
	ErrExists       = errors.New("files: arquivo ja existe")
	ErrTooLarge     = errors.New("files: arquivo excede o tamanho maximo")
	ErrSizeMismatch = errors.New("files: tamanho recebido difere do anunciado")
)

// So aceita um componente de caminho. O os.Root ja impede sair do diretorio,
// mas recusar cedo da uma mensagem de erro melhor ao cliente e evita nomes
// que quebram terminal/log (caracteres de controle).
func ValidateName(name string) error {
	switch {
	case name == "", len(name) > MaxNameLen:
		return fmt.Errorf("%w: tamanho %d", ErrInvalidName, len(name))
	case !utf8.ValidString(name):
		return fmt.Errorf("%w: UTF-8 invalido", ErrInvalidName)
	case strings.ContainsAny(name, `/\`):
		return fmt.Errorf("%w: %q contem separador de caminho", ErrInvalidName, name)
	case strings.HasPrefix(name, "."):
		return fmt.Errorf("%w: %q comeca com ponto", ErrInvalidName, name)
	case strings.ContainsFunc(name, unicode.IsControl):
		return fmt.Errorf("%w: %q contem caractere de controle", ErrInvalidName, name)
	}
	return nil
}

type Entry struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

// Todo acesso passa por os.Root, que barra fuga do diretorio inclusive via
// link simbolico, coisa que validar o nome sozinho nao garante.
type Catalog struct {
	root *os.Root

	mu     sync.Mutex
	hashes map[string]cachedHash
}

type cachedHash struct {
	size  int64
	mtime time.Time
	sum   [sha256.Size]byte
}

func OpenCatalog(dir string) (*Catalog, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("files: abrindo diretorio %q: %w", dir, err)
	}
	return &Catalog{root: root, hashes: map[string]cachedHash{}}, nil
}

func (c *Catalog) Dir() string { return c.root.Name() }

func (c *Catalog) Close() error { return c.root.Close() }

func (c *Catalog) List() ([]Entry, error) {
	d, err := c.root.Open(".")
	if err != nil {
		return nil, err
	}
	defer d.Close()
	des, err := d.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	out := make([]Entry, 0, len(des))
	for _, de := range des {
		if !de.Type().IsRegular() || ValidateName(de.Name()) != nil {
			continue
		}
		info, err := de.Info()
		if err != nil {
			continue // removido entre ReadDir e Info
		}
		out = append(out, Entry{Name: de.Name(), Size: info.Size()})
	}
	slices.SortFunc(out, func(a, b Entry) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

func (c *Catalog) Open(name string) (*os.File, int64, error) {
	if err := ValidateName(name); err != nil {
		return nil, 0, err
	}
	f, err := c.root.Open(name)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, 0, fmt.Errorf("%w: %q", ErrNotFound, name)
		}
		return nil, 0, err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, 0, err
	}
	if !info.Mode().IsRegular() {
		f.Close()
		return nil, 0, fmt.Errorf("%w: %q nao e um arquivo regular", ErrNotFound, name)
	}
	if info.Size() > MaxFileSize {
		f.Close()
		return nil, 0, fmt.Errorf("%w: %q", ErrTooLarge, name)
	}
	return f, info.Size(), nil
}

// Cache por (tamanho, mtime) para nao reler o arquivo inteiro a cada GET; o
// META precisa do hash antes do primeiro DATA, entao isso vira latencia.
func (c *Catalog) Hash(name string) ([sha256.Size]byte, error) {
	f, _, err := c.Open(name)
	if err != nil {
		return [sha256.Size]byte{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return [sha256.Size]byte{}, err
	}

	c.mu.Lock()
	ch, ok := c.hashes[name]
	c.mu.Unlock()
	if ok && ch.size == info.Size() && ch.mtime.Equal(info.ModTime()) {
		return ch.sum, nil
	}

	sum, err := HashReader(f)
	if err != nil {
		return sum, err
	}
	c.mu.Lock()
	c.hashes[name] = cachedHash{size: info.Size(), mtime: info.ModTime(), sum: sum}
	c.mu.Unlock()
	return sum, nil
}

func (c *Catalog) exists(name string) (bool, error) {
	_, err := c.root.Lstat(name)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return false, err
}

func HashReader(r io.Reader) ([sha256.Size]byte, error) {
	h := sha256.New()
	var sum [sha256.Size]byte
	if _, err := io.Copy(h, r); err != nil {
		return sum, err
	}
	h.Sum(sum[:0])
	return sum, nil
}

// Fora do Catalog porque o cliente pode enviar arquivo de qualquer caminho.
func HashFile(path string) ([sha256.Size]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return [sha256.Size]byte{}, err
	}
	defer f.Close()
	return HashReader(f)
}
