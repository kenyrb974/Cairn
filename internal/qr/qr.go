// Package qr draws QR codes (ISO/IEC 18004) as SVG, for the address an
// authenticator app scans when an account turns on two-factor login.
// It only does what that needs: byte mode, error correction level M,
// versions 1 to 10 (up to 213 bytes). The console has no JavaScript and
// Cairn keeps its dependencies to the MongoDB driver, hence this package.
package qr

import (
	"errors"
	"fmt"
	"strings"
)

// version holds the level M block structure of one version.
type version struct {
	total   int // codewords
	ecc     int // error correction codewords per block
	blocks  int
	aligns  []int
	dataCap int // data codewords
}

var versions = []version{
	{}, // 0 unused
	{26, 10, 1, nil, 16},
	{44, 16, 1, []int{6, 18}, 28},
	{70, 26, 1, []int{6, 22}, 44},
	{100, 18, 2, []int{6, 26}, 64},
	{134, 24, 2, []int{6, 30}, 86},
	{172, 16, 4, []int{6, 34}, 108},
	{196, 18, 4, []int{6, 22, 38}, 124},
	{242, 22, 4, []int{6, 24, 42}, 154},
	{292, 22, 5, []int{6, 26, 46}, 182},
	{346, 26, 5, []int{6, 28, 50}, 216},
}

// Code is a square of modules; true is dark.
type Code struct {
	Size    int
	modules [][]bool
}

func (c *Code) Dark(x, y int) bool { return c.modules[y][x] }

var ErrTooLong = errors.New("qr: text too long")

// EncodeFirst encodes the first text that fits.
func EncodeFirst(texts ...string) (c *Code, err error) {
	err = ErrTooLong
	for _, t := range texts {
		if c, err = Encode(t); !errors.Is(err, ErrTooLong) {
			return c, err
		}
	}
	return nil, err
}

// Encode builds the smallest code that holds text.
func Encode(text string) (*Code, error) {
	data := []byte(text)
	ver := 0
	for v := 1; v < len(versions); v++ {
		countBits := 8
		if v >= 10 {
			countBits = 16
		}
		if 4+countBits+8*len(data) <= versions[v].dataCap*8 {
			ver = v
			break
		}
	}
	if ver == 0 {
		return nil, ErrTooLong
	}
	vi := versions[ver]

	// Bit stream: mode, count, bytes, terminator, padding.
	var bits bitBuf
	bits.add(0b0100, 4)
	if ver >= 10 {
		bits.add(len(data), 16)
	} else {
		bits.add(len(data), 8)
	}
	for _, b := range data {
		bits.add(int(b), 8)
	}
	capBits := vi.dataCap * 8
	bits.add(0, min(4, capBits-len(bits)))
	bits.add(0, (8-len(bits)%8)%8)
	for pad := 0xEC; len(bits) < capBits; pad ^= 0xEC ^ 0x11 {
		bits.add(pad, 8)
	}
	cw := make([]byte, vi.dataCap)
	for i, b := range bits {
		if b {
			cw[i>>3] |= 1 << (7 - i&7)
		}
	}

	c := newCode(ver)
	c.drawFunctions(ver)
	c.drawCodewords(interleave(cw, vi))
	best, bestScore := 0, -1
	for m := 0; m < 8; m++ {
		c.applyMask(m)
		c.drawFormat(m)
		if s := c.penalty(); bestScore < 0 || s < bestScore {
			best, bestScore = m, s
		}
		c.applyMask(m) // undo (XOR)
	}
	c.applyMask(best)
	c.drawFormat(best)
	return &Code{Size: c.size, modules: c.modules}, nil
}

type bitBuf []bool

func (b *bitBuf) add(v, n int) {
	for i := n - 1; i >= 0; i-- {
		*b = append(*b, (v>>i)&1 == 1)
	}
}

type builder struct {
	size     int
	modules  [][]bool
	function [][]bool
}

func newCode(ver int) *builder {
	n := ver*4 + 17
	b := &builder{size: n, modules: make([][]bool, n), function: make([][]bool, n)}
	for i := range n {
		b.modules[i] = make([]bool, n)
		b.function[i] = make([]bool, n)
	}
	return b
}

func (b *builder) set(x, y int, dark bool) {
	b.modules[y][x] = dark
	b.function[y][x] = true
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func (b *builder) drawFunctions(ver int) {
	n := b.size
	for i := range n { // timing patterns
		b.set(6, i, i%2 == 0)
		b.set(i, 6, i%2 == 0)
	}
	for _, p := range [][2]int{{3, 3}, {n - 4, 3}, {3, n - 4}} { // finders and separators
		for dy := -4; dy <= 4; dy++ {
			for dx := -4; dx <= 4; dx++ {
				x, y := p[0]+dx, p[1]+dy
				if x < 0 || y < 0 || x >= n || y >= n {
					continue
				}
				d := max(abs(dx), abs(dy))
				b.set(x, y, d != 2 && d != 4)
			}
		}
	}
	al := versions[ver].aligns
	last := len(al) - 1
	for i := range al {
		for j := range al {
			if (i == 0 && j == 0) || (i == 0 && j == last) || (i == last && j == 0) {
				continue
			}
			for dy := -2; dy <= 2; dy++ {
				for dx := -2; dx <= 2; dx++ {
					b.set(al[i]+dx, al[j]+dy, max(abs(dx), abs(dy)) != 1)
				}
			}
		}
	}
	b.drawFormat(0) // reserves the area; redrawn with the chosen mask
	if ver >= 7 {
		rem := ver
		for range 12 {
			rem = (rem << 1) ^ ((rem >> 11) * 0x1F25)
		}
		bits := ver<<12 | rem
		for i := range 18 {
			dark := (bits>>i)&1 == 1
			x, y := n-11+i%3, i/3
			b.set(x, y, dark)
			b.set(y, x, dark)
		}
	}
}

// drawFormat writes level M (00) and the mask, twice.
func (b *builder) drawFormat(mask int) {
	data := mask // level M is 00
	rem := data
	for range 10 {
		rem = (rem << 1) ^ ((rem >> 9) * 0x537)
	}
	bits := (data<<10 | rem) ^ 0x5412
	bit := func(i int) bool { return (bits>>i)&1 == 1 }
	n := b.size
	for i := 0; i <= 5; i++ {
		b.set(8, i, bit(i))
	}
	b.set(8, 7, bit(6))
	b.set(8, 8, bit(7))
	b.set(7, 8, bit(8))
	for i := 9; i < 15; i++ {
		b.set(14-i, 8, bit(i))
	}
	for i := range 8 {
		b.set(n-1-i, 8, bit(i))
	}
	for i := 8; i < 15; i++ {
		b.set(8, n-15+i, bit(i))
	}
	b.set(8, n-8, true) // dark module
}

func (b *builder) drawCodewords(data []byte) {
	n := b.size
	i := 0
	for right := n - 1; right >= 1; right -= 2 {
		if right == 6 {
			right = 5
		}
		for vert := range n {
			for j := range 2 {
				x := right - j
				y := vert
				if (right+1)&2 == 0 {
					y = n - 1 - vert
				}
				if !b.function[y][x] && i < len(data)*8 {
					b.modules[y][x] = (data[i>>3]>>(7-i&7))&1 == 1
					i++
				}
			}
		}
	}
}

func (b *builder) applyMask(mask int) {
	for y := range b.size {
		for x := range b.size {
			var inv bool
			switch mask {
			case 0:
				inv = (x+y)%2 == 0
			case 1:
				inv = y%2 == 0
			case 2:
				inv = x%3 == 0
			case 3:
				inv = (x+y)%3 == 0
			case 4:
				inv = (x/3+y/2)%2 == 0
			case 5:
				inv = x*y%2+x*y%3 == 0
			case 6:
				inv = (x*y%2+x*y%3)%2 == 0
			case 7:
				inv = ((x+y)%2+x*y%3)%2 == 0
			}
			if inv && !b.function[y][x] {
				b.modules[y][x] = !b.modules[y][x]
			}
		}
	}
}

// penalty scores a masked code (lower is better), per the standard rules.
func (b *builder) penalty() int {
	n := b.size
	score := 0
	at := func(x, y int, row bool) bool {
		if row {
			return b.modules[y][x]
		}
		return b.modules[x][y]
	}
	finder := []bool{true, false, true, true, true, false, true}
	for _, row := range []bool{true, false} {
		for y := range n {
			run := 1
			for x := 1; x <= n; x++ {
				if x < n && at(x, y, row) == at(x-1, y, row) {
					run++
					continue
				}
				if run >= 5 {
					score += 3 + run - 5
				}
				run = 1
			}
			// 1:1:3:1:1 pattern with 4 light modules on one side.
			for x := 0; x+7 <= n; x++ {
				match := true
				for k := range 7 {
					if at(x+k, y, row) != finder[k] {
						match = false
						break
					}
				}
				if !match {
					continue
				}
				light := func(from, to int) bool {
					for k := from; k < to; k++ {
						if k >= 0 && k < n && at(k, y, row) {
							return false
						}
					}
					return true
				}
				if light(x-4, x) || light(x+7, x+11) {
					score += 40
				}
			}
		}
	}
	dark := 0
	for y := range n {
		for x := range n {
			if b.modules[y][x] {
				dark++
			}
			if x+1 < n && y+1 < n {
				c := b.modules[y][x]
				if b.modules[y][x+1] == c && b.modules[y+1][x] == c && b.modules[y+1][x+1] == c {
					score += 3
				}
			}
		}
	}
	total := n * n
	k := (abs(dark*20-total*10)+total-1)/total - 1
	score += max(k, 0) * 10
	return score
}

// --- Reed-Solomon over GF(256), polynomial 0x11D ---------------------------

func gfMul(x, y byte) byte {
	var z int
	for i := 7; i >= 0; i-- {
		z = (z << 1) ^ ((z >> 7) * 0x11D)
		z ^= int((y>>i)&1) * int(x)
	}
	return byte(z)
}

func rsDivisor(degree int) []byte {
	r := make([]byte, degree)
	r[degree-1] = 1
	root := byte(1)
	for range degree {
		for j := range r {
			r[j] = gfMul(r[j], root)
			if j+1 < len(r) {
				r[j] ^= r[j+1]
			}
		}
		root = gfMul(root, 0x02)
	}
	return r
}

func rsRemainder(data, div []byte) []byte {
	r := make([]byte, len(div))
	for _, b := range data {
		f := b ^ r[0]
		copy(r, r[1:])
		r[len(r)-1] = 0
		for i := range r {
			r[i] ^= gfMul(div[i], f)
		}
	}
	return r
}

// interleave splits data in blocks, adds their error correction, and
// interleaves them.
func interleave(data []byte, v version) []byte {
	short := v.blocks - v.total%v.blocks
	shortLen := v.total / v.blocks
	div := rsDivisor(v.ecc)
	var blocks [][]byte
	k := 0
	for i := range v.blocks {
		n := shortLen - v.ecc
		if i >= short {
			n++
		}
		dat := data[k : k+n]
		k += n
		blk := append([]byte{}, dat...)
		if i < short {
			blk = append(blk, 0)
		}
		blk = append(blk, rsRemainder(dat, div)...)
		blocks = append(blocks, blk)
	}
	out := make([]byte, 0, v.total)
	for i := range blocks[0] {
		for j, blk := range blocks {
			if i != shortLen-v.ecc || j >= short {
				out = append(out, blk[i])
			}
		}
	}
	return out
}

// SVG draws the code with a 4-module quiet zone, dark on white whatever
// the console theme, scaled to fit its container.
func (c *Code) SVG() string {
	const quiet = 4
	full := c.Size + 2*quiet
	var sb strings.Builder
	fmt.Fprintf(&sb, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" shape-rendering="crispEdges" role="img" aria-label="QR code">`, full, full)
	fmt.Fprintf(&sb, `<rect width="%d" height="%d" fill="#fff"/><path fill="#000" d="`, full, full)
	for y := range c.Size {
		for x := range c.Size {
			if c.modules[y][x] {
				fmt.Fprintf(&sb, "M%d %dh1v1h-1z", x+quiet, y+quiet)
			}
		}
	}
	sb.WriteString(`"/></svg>`)
	return sb.String()
}
