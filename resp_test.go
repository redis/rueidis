package rueidis

import (
	"bufio"
	"bytes"
	crand "crypto/rand"
	"errors"
	"io"
	"math"
	"math/rand"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"unsafe"
)

const iteration = 100

var generators = map[byte]func(i int64, f float64, str string) string{}

//gocyclo:ignore
func init() {
	generators['$'] = func(i int64, f float64, str string) string {
		return strconv.Itoa(len(str)) + "\r\n" + str + "\r\n"
	}
	generators['!'] = generators['$']
	generators['='] = generators['$']
	generators['+'] = func(i int64, f float64, str string) string {
		return str + "\r\n"
	}
	generators['-'] = generators['+']
	generators['('] = generators['+'] // big number as string
	generators[':'] = func(i int64, f float64, str string) string {
		return strconv.FormatInt(i, 10) + "\r\n"
	}
	generators['_'] = func(i int64, f float64, str string) string {
		return "\r\n"
	}
	generators[','] = func(i int64, f float64, str string) string {
		return strconv.FormatFloat(f, 'f', -1, 64) + "\r\n"
	}
	generators['#'] = func(i int64, f float64, str string) string {
		if i%2 == 1 {
			return "t\r\n"
		}
		return "f\r\n"
	}
	generators['*'] = func(i int64, f float64, str string) string {
		l := i%20 + 1
		if l == 0 {
			l = 1
		}
		if l < 0 {
			l *= -1
		}
		sb := strings.Builder{}
		sb.WriteString(strconv.FormatInt(l, 10))
		sb.WriteString("\r\n")
		for {
			for k, g := range generators {
				if k == '*' || k == '%' || k == '~' || k == '>' {
					continue
				}
				sb.WriteByte(k)
				sb.WriteString(g(i, f, random(k == '+' || k == '-' || k == '(')))
				l--
				if l == 0 {
					return sb.String()
				}
			}
		}
	}
	generators['%'] = func(i int64, f float64, str string) string {
		l := i % 20
		if l == 0 {
			l = 1
		}
		if l < 0 {
			l *= -1
		}
		sb := strings.Builder{}
		sb.WriteString(strconv.FormatInt(l, 10))
		sb.WriteString("\r\n")
		l *= 2
		for {
			for k, g := range generators {
				if k == '*' || k == '%' || k == '~' || k == '>' {
					continue
				}
				sb.WriteByte(k)
				sb.WriteString(g(i, f, random(k == '+' || k == '-' || k == '(')))
				l--
				if l == 0 {
					return sb.String()
				}
			}
		}
	}
	generators['~'] = generators['*']
	generators['>'] = generators['*']
}

func TestReadNextMessage(t *testing.T) {
	b := bytes.NewBuffer(nil)
	r := bufio.NewReader(b)

	for range iteration {
		for k, g := range generators {
			b.WriteByte(k)
			b.WriteString(g(rand.Int63(), rand.Float64(), random(k == '+' || k == '-' || k == '(')))
			msg, err := readNextMessage(r)
			if err != nil {
				t.Fatalf("unexpected error %v", err)
			}
			if msg.typ != k {
				t.Fatalf("unexpected msg type, expected %v, got %v", k, msg.typ)
			}
			// TODO test msg value
		}
	}
}

func TestWriteCmdAndRead(t *testing.T) {
	for range iteration {
		b := bytes.NewBuffer(nil)
		o := bufio.NewWriter(b)
		cmd := make([]string, randN(20))
		for i := range cmd {
			cmd[i] = random(false)
		}
		if err := writeCmd(o, cmd); err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		_ = o.Flush()
		if m, err := readNextMessage(bufio.NewReader(b)); err != nil {
			t.Fatalf("unexpected err %v", err)
		} else if m.typ != '*' {
			t.Fatalf("unexpected m.typ: expected *, got %v", m.typ)
		} else if len(m.values()) != len(cmd) {
			t.Fatalf("unexpected m.values: expected %v, got %v", len(cmd), len(m.values()))
		} else {
			for i, v := range m.values() {
				if v.typ != '$' {
					t.Fatalf("unexpected v.values: expected $, got %v", v.typ)
				}
				if v.string() != cmd[i] {
					t.Fatalf("unexpected v.string\n expected %v \n got %v", cmd[i], v.string())
				}
			}
		}
	}
}

func TestWriteNNearlyFullBuffer(t *testing.T) {
	pad := make([]byte, 64)
	for _, n := range []int{10, 1000, 1000000, math.MaxInt} {
		want := "$" + strconv.Itoa(n) + "\r\n"
		for used := 0; used <= len(pad); used++ {
			out := &bytes.Buffer{}
			w := bufio.NewWriterSize(out, len(pad))
			_, _ = w.Write(pad[:used])
			if err := writeN(w, '$', n); err != nil {
				t.Fatalf("writeN(%d) with %d used bytes: %v", n, used, err)
			}
			_ = w.Flush()
			if got := out.String()[used:]; got != want {
				t.Fatalf("writeN(%d) with %d used bytes: got %q, want %q", n, used, got, want)
			}
			w.Reset(io.Discard)
			if allocs := testing.AllocsPerRun(10, func() {
				w.Reset(io.Discard)
				_, _ = w.Write(pad[:used])
				_ = writeN(w, '$', n)
			}); allocs != 0 {
				t.Fatalf("writeN(%d) with %d used bytes: %v allocs", n, used, allocs)
			}
		}
	}
}

func TestReadI(t *testing.T) {
	for range iteration {
		int1 := rand.Int63() - rand.Int63()
		int2, err := readI(source(strconv.FormatInt(int1, 10)))
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if int1 != int2 {
			t.Fatalf("readI fail to read the int: \n expected: %v \n got: %v", int1, int2)
		}
	}
}

func TestReadBoolean(t *testing.T) {
	data := "#t\r\n"
	for i := 1; i <= len(data); i++ {
		m, err := readNextMessage(bufio.NewReader(io.LimitReader(strings.NewReader(data), int64(i))))
		if i < len(data) {
			if err == nil {
				t.Fatalf("unexpected no error: %v", i)
			}
		} else {
			if err != nil {
				t.Fatal(err)
			}
			if m.typ != '#' {
				t.Fatalf("unexpected msg type %v", m.typ)
			}
			if m.intlen != 1 {
				t.Fatalf("unexpected msg integer %v", m.intlen)
			}
		}
	}
}

func TestReadString(t *testing.T) {
	data := "+Hello word\r\n"
	for i := 1; i <= len(data); i++ {
		m, err := readNextMessage(bufio.NewReader(io.LimitReader(strings.NewReader(data), int64(i))))
		if i < len(data) {
			if err == nil {
				t.Fatalf("unexpected no error: %v", i)
			}
		} else {
			if err != nil {
				t.Fatal(err)
			}
			if m.typ != '+' {
				t.Fatalf("unexpected msg type %v", m.typ)
			}
			if m.string() != "Hello word" {
				t.Fatalf("unexpected msg string %v", m.string())
			}
		}
	}
}

func TestReadStringStream(t *testing.T) {
	data := "+Hello word\r\n"
	for i := 1; i <= len(data); i++ {
		buf := bytes.NewBuffer(nil)
		n, err, clean := streamTo(bufio.NewReader(io.LimitReader(strings.NewReader(data), int64(i))), buf)
		if i < len(data) {
			if err == nil {
				t.Fatalf("unexpected no error: %v", i)
			}
		} else {
			if err != nil {
				t.Fatal(err)
			}
			if buf.String() != "Hello word" {
				t.Fatalf("unexpected msg string %v", buf.String())
			}
			if n != int64(buf.Len()) {
				t.Fatalf("unexpected msg len %v", buf.Len())
			}
			if !clean {
				t.Fatalf("unexpected clean value %v", clean)
			}
		}
	}
}

func TestReadErrorStream(t *testing.T) {
	data := "-Err: word\r\n"
	for i := 1; i <= len(data); i++ {
		buf := bytes.NewBuffer(nil)
		n, err, clean := streamTo(bufio.NewReader(io.LimitReader(strings.NewReader(data), int64(i))), buf)
		if i < len(data) {
			if err == nil {
				t.Fatalf("unexpected no error: %v", i)
			}
		} else {
			if err == nil {
				t.Fatal(err)
			}
			if err.Error() != "Err: word" {
				t.Fatalf("unexpected msg string %v", err.Error())
			}
			if n != 0 {
				t.Fatalf("unexpected msg len %v", buf.Len())
			}
			if !clean {
				t.Fatalf("unexpected clean value %v", clean)
			}
		}
	}
}

func TestReadIntegerStream(t *testing.T) {
	data := ":-1234567\r\n"
	for i := 1; i <= len(data); i++ {
		buf := bytes.NewBuffer(nil)
		n, err, clean := streamTo(bufio.NewReader(io.LimitReader(strings.NewReader(data), int64(i))), buf)
		if i < len(data) {
			if err == nil {
				t.Fatalf("unexpected no error: %v", i)
			}
		} else {
			if err != nil {
				t.Fatal(err)
			}
			if buf.String() != "-1234567" {
				t.Fatalf("unexpected msg string %v", buf.String())
			}
			if n != int64(buf.Len()) {
				t.Fatalf("unexpected msg len %v", buf.Len())
			}
			if !clean {
				t.Fatalf("unexpected clean value %v", clean)
			}
		}
	}
}

func TestReadPrefixPushIntegerStream(t *testing.T) {
	data := ">2\r\n+ignore\r\n+ignore\r\n:-1234567\r\n"
	for i := 1; i <= len(data); i++ {
		buf := bytes.NewBuffer(nil)
		n, err, clean := streamTo(bufio.NewReader(io.LimitReader(strings.NewReader(data), int64(i))), buf)
		if i < len(data) {
			if err == nil {
				t.Fatalf("unexpected no error: %v", i)
			}
		} else {
			if err != nil {
				t.Fatal(err)
			}
			if buf.String() != "-1234567" {
				t.Fatalf("unexpected msg string %v", buf.String())
			}
			if n != int64(buf.Len()) {
				t.Fatalf("unexpected msg len %v", buf.Len())
			}
			if !clean {
				t.Fatalf("unexpected clean value %v", clean)
			}
		}
	}
}

func TestReadComplexTypesStream(t *testing.T) {
	data := "%1\r\n+ignore\r\n+ignore\r\n"
	for i := 1; i <= len(data); i++ {
		buf := bytes.NewBuffer(nil)
		n, err, clean := streamTo(bufio.NewReader(io.LimitReader(strings.NewReader(data), int64(i))), buf)
		if i < len(data) {
			if err == nil {
				t.Fatalf("unexpected no error: %v", i)
			}
		} else {
			if !strings.HasPrefix(err.Error(), "unsupported") {
				t.Fatal(err)
			}
			if n != 0 {
				t.Fatalf("unexpected msg len %v", buf.Len())
			}
			if !clean {
				t.Fatalf("unexpected clean value %v", clean)
			}
		}
	}
}

func TestReadStringCRLFErr(t *testing.T) {
	data := "+\n"
	if _, err := readNextMessage(bufio.NewReader(strings.NewReader(data))); err.Error() != unexpectedNoCRLF {
		t.Fatalf("unexpected err %v", err)
	}
}

func TestReadStringStreamCRLFErr(t *testing.T) {
	data := "+\n"
	buf := bytes.NewBuffer(nil)
	if _, err, _ := streamTo(bufio.NewReader(strings.NewReader(data)), buf); err.Error() != unexpectedNoCRLF {
		t.Fatalf("unexpected err %v", err)
	}
}

func TestReadChunkedString(t *testing.T) {
	data := "$?\r\n;4\r\nHell\r\n;5\r\no wor\r\n;1\r\nd\r\n;0\r\n"
	for i := 1; i <= len(data); i++ {
		m, err := readNextMessage(bufio.NewReader(io.LimitReader(strings.NewReader(data), int64(i))))
		if i < len(data) {
			if err == nil {
				t.Fatalf("unexpected no error: %v", i)
			}
		} else {
			if err != nil {
				t.Fatal(err)
			}
			if m.typ != '$' {
				t.Fatalf("unexpected msg type %v", m.typ)
			}
			if m.string() != "Hello word" {
				t.Fatalf("unexpected msg string %v", m.string())
			}
		}
	}
}

func TestReadChunkedStringStream(t *testing.T) {
	data := "$?\r\n;4\r\nHell\r\n;5\r\no wor\r\n;1\r\nd\r\n;0\r\n"
	for i := 1; i <= len(data); i++ {
		buf := bytes.NewBuffer(nil)
		n, err, clean := streamTo(bufio.NewReader(io.LimitReader(strings.NewReader(data), int64(i))), buf)
		if i < len(data) {
			if err == nil {
				t.Fatalf("unexpected no error: %v", i)
			}
		} else {
			if err != nil {
				t.Fatal(err)
			}
			if buf.String() != "Hello word" {
				t.Fatalf("unexpected msg string %v", buf.String())
			}
			if n != int64(buf.Len()) {
				t.Fatalf("unexpected msg len %v", buf.Len())
			}
			if !clean {
				t.Fatalf("unexpected clean value %v", clean)
			}
		}
	}
}

func TestReadChunkedStringStreamDestinationFull(t *testing.T) {
	data := "$?\r\n;4\r\nHell\r\n;5\r\no wor\r\n;1\r\nd\r\n;0\r\n"
	buf := &limitedbuffer{buf: make([]byte, 1)}
	n, err, clean := streamTo(bufio.NewReader(strings.NewReader(data)), buf)
	if n != 1 || err != io.EOF || buf.String() != "H" {
		t.Fatalf("unexpected stream result: n=%d, err=%v, data=%q", n, err, buf.String())
	}
	if clean {
		t.Fatal("partially consumed chunked response must not be marked clean")
	}
}

func TestReadChunkedArray(t *testing.T) {
	data := "*?\r\n:1\r\n:2\r\n:3\r\n.\r\n"

	for i := 1; i <= len(data); i++ {
		m, err := readNextMessage(bufio.NewReader(io.LimitReader(strings.NewReader(data), int64(i))))
		if i < len(data) {
			if err == nil {
				t.Fatalf("unexpected no error: %v", i)
			}
		} else {
			if err != nil {
				t.Fatal(err)
			}
			if m.typ != '*' {
				t.Fatalf("unexpected msg type %v", m.typ)
			}
			if len(m.values()) != 3 {
				t.Fatalf("unexpected msg values length %v", len(m.values()))
			}
			for i, v := range m.values() {
				if v.typ != ':' || v.intlen != int64(i+1) {
					t.Fatalf("unexpected msg values %v", m.values())
				}
			}
		}
	}
}

func TestReadChunkedMap(t *testing.T) {
	data := "%?\r\n:1\r\n:2\r\n:3\r\n:4\r\n.\r\n"

	for i := 1; i <= len(data); i++ {
		m, err := readNextMessage(bufio.NewReader(io.LimitReader(strings.NewReader(data), int64(i))))
		if i < len(data) {
			if err == nil {
				t.Fatalf("unexpected no error: %v", i)
			}
		} else {
			if err != nil {
				t.Fatal(err)
			}
			if m.typ != '%' {
				t.Fatalf("unexpected msg type %v", m.typ)
			}
			if len(m.values()) != 4 {
				t.Fatalf("unexpected msg values length %v", len(m.values()))
			}
			for i, v := range m.values() {
				if v.typ != ':' || v.intlen != int64(i+1) {
					t.Fatalf("unexpected msg values %v", m.values())
				}
			}
		}
	}
}

// https://github.com/redis/redis-specifications/blob/master/protocol/RESP3.md#attribute-type
func TestReadAttr(t *testing.T) {
	data := "|1\r\n+key-popularity\r\n%2\r\n$1\r\na\r\n,0.1923\r\n$1\r\nb\r\n,0.0012\r\n*2\r\n:2039123\r\n:9543892\r\n"

	for i := 1; i <= len(data); i++ {
		m, err := readNextMessage(bufio.NewReader(io.LimitReader(strings.NewReader(data), int64(i))))
		if i < len(data) {
			if err == nil {
				t.Fatalf("unexpected no error: %v", i)
			}
		} else {
			if err != nil {
				t.Fatal(err)
			}
			if m.typ != '*' {
				t.Fatalf("unexpected msg type %v", m.typ)
			}
			if m.values()[0].intlen != 2039123 {
				t.Fatalf("unexpected msg values[0] %v", m.values()[0])
			}
			if m.values()[1].intlen != 9543892 {
				t.Fatalf("unexpected msg values[0] %v", m.values()[1])
			}
			if !reflect.DeepEqual(*m.attrs, slicemsg('|', []RedisMessage{
				strmsg('+', "key-popularity"),
				slicemsg('%', []RedisMessage{
					strmsg('$', "a"),
					strmsg(',', "0.1923"),
					strmsg('$', "b"),
					strmsg(',', "0.0012"),
				}),
			})) {
				t.Fatalf("unexpected msg attr %v", m.attrs)
			}
		}
	}
}

func TestReadRESP2NullString(t *testing.T) {
	data := "$-1\r\n"
	for i := 1; i <= len(data); i++ {
		m, err := readNextMessage(bufio.NewReader(io.LimitReader(strings.NewReader(data), int64(i))))
		if i < len(data) {
			if err == nil {
				t.Fatalf("unexpected no error: %v", i)
			}
		} else {
			if err != nil {
				t.Fatal(err)
			}
			if m.typ != '_' {
				t.Fatalf("unexpected msg type %v", m.typ)
			}
		}
	}
}

func TestReadRESP3NullStream(t *testing.T) {
	data := "_\r\n"
	for i := 1; i <= len(data); i++ {
		buf := bytes.NewBuffer(nil)
		n, err, clean := streamTo(bufio.NewReader(io.LimitReader(strings.NewReader(data), int64(i))), buf)
		if i < len(data) {
			if err == nil {
				t.Fatalf("unexpected no error: %v", i)
			}
		} else {
			if m, ok := err.(*RedisError); !ok {
				t.Fatal(err)
			} else if m.typ != '_' {
				t.Fatalf("unexpected msg type %v", m.typ)
			}
			if !clean {
				t.Fatalf("unexpected clean value %v", clean)
			}
			if n != 0 {
				t.Fatalf("unexpected n value %v", n)
			}
		}
	}
}

func TestReadRESP2NullStringStream(t *testing.T) {
	data := "$-1\r\n"
	for i := 1; i <= len(data); i++ {
		buf := bytes.NewBuffer(nil)
		n, err, clean := streamTo(bufio.NewReader(io.LimitReader(strings.NewReader(data), int64(i))), buf)
		if i < len(data) {
			if err == nil {
				t.Fatalf("unexpected no error: %v", i)
			}
		} else {
			if m, ok := err.(*RedisError); !ok {
				t.Fatal(err)
			} else if m.typ != '_' {
				t.Fatalf("unexpected msg type %v", m.typ)
			}
			if !clean {
				t.Fatalf("unexpected clean value %v", clean)
			}
			if n != 0 {
				t.Fatalf("unexpected n value %v", n)
			}
		}
	}
}

func TestReadRESP2NullStringInArray(t *testing.T) {
	data := "*3\r\n$5\r\nhello\r\n$-1\r\n$5\r\nworld\r\n"
	for i := 1; i <= len(data); i++ {
		m, err := readNextMessage(bufio.NewReader(io.LimitReader(strings.NewReader(data), int64(i))))
		if i < len(data) {
			if err == nil {
				t.Fatalf("unexpected no error: %v", i)
			}
		} else {
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(m, slicemsg(
				'*',
				[]RedisMessage{
					strmsg('$', "hello"),
					{typ: '_'},
					strmsg('$', "world"),
				},
			)) {
				t.Fatalf("unexpected msg %v", m)
			}
		}
	}
}

func TestReadRESP2NullArray(t *testing.T) {
	data := "*-1\r\n"
	for i := 1; i <= len(data); i++ {
		m, err := readNextMessage(bufio.NewReader(io.LimitReader(strings.NewReader(data), int64(i))))
		if i < len(data) {
			if err == nil {
				t.Fatalf("unexpected no error: %v", i)
			}
		} else {
			if err != nil {
				t.Fatal(err)
			}
			if m.typ != '_' {
				t.Fatalf("unexpected msg type %v", m.typ)
			}
		}
	}
}

func TestWriteBReadB(t *testing.T) {
	TWriterAndReader(t, writeB, readB, false)
}

func TestWriteSReadS(t *testing.T) {
	TWriterAndReader(t, writeS, readS, true)
}

func TWriterAndReader(t *testing.T, writer func(*bufio.Writer, byte, string) error, reader func(*bufio.Reader) (*byte, int64, error), trim bool) {
	for range iteration {
		b := bytes.NewBuffer(nil)
		o := bufio.NewWriter(b)
		str1 := random(trim)
		if err := writer(o, str1[0], str1); err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		_ = o.Flush()
		r := bufio.NewReader(b)
		if id, err := r.ReadByte(); err != nil {
			t.Fatalf("unexpected err: %v", err)
		} else if id != str1[0] {
			t.Fatalf("unexpected id: expected %v, got %v", str1[0], id)
		}
		if str2bytes, str2len, err := reader(r); err != nil {
			t.Fatalf("unexpected err: %v", err)
		} else if str1 != unsafe.String(str2bytes, str2len) {
			t.Fatalf("fail to read the string: \n expected: %v \n got: %v", str1, unsafe.String(str2bytes, str2len))
		}
	}
}

func TestRand(t *testing.T) {
	read := func(in *bufio.Reader) (m RedisMessage, err error) {
		m, err = readNextMessage(in)
		return
	}
	for range iteration {
		if _, err := read(bufio.NewReader(strings.NewReader(random(false)))); err != nil {
			if err != io.EOF &&
				err.Error() != "panic as expected" &&
				err.Error() != "unbounded redis message" &&
				!strings.HasPrefix(err.Error(), unexpectedNoCRLF) &&
				!strings.HasPrefix(err.Error(), unexpectedNumByte) &&
				!strings.HasPrefix(err.Error(), unknownMessageType) {
				t.Fatalf("unexpected err %v", err)
			}
		}
	}
}

func TestChunkedStringRand(t *testing.T) {
	chunkedPrefix := "$?\n;"

	read := func(in *bufio.Reader) (m RedisMessage, err error) {
		m, err = readNextMessage(in)
		return
	}

	for range iteration {
		if _, err := read(bufio.NewReader(strings.NewReader(chunkedPrefix + random(false)))); err != nil &&
			err != io.EOF &&
			err != errChunked &&
			!strings.HasPrefix(err.Error(), unexpectedNoCRLF) &&
			!strings.HasPrefix(err.Error(), unexpectedNumByte) &&
			!strings.HasPrefix(err.Error(), unknownMessageType) {
			t.Fatalf("unexpected err %v", err)
		}
	}
}

func source(str string) *bufio.Reader {
	return bufio.NewReader(bytes.NewReader(append([]byte(str), '\r', '\n')))
}

func random(trim bool) string {
retry:
	bs := make([]byte, randN(5000))
	if _, err := crand.Read(bs); err != nil {
		panic(err)
	}
	if trim {
		if v := strings.NewReplacer("\r", "", "\n", "").Replace(string(bs)); len(v) != 0 {
			return v
		}
		goto retry
	}
	return string(bs)
}

func randN(n int) (v int) {
	for v == 0 {
		v = rand.Intn(n)
	}
	return
}

// streamErrWriter reports a real error together with a short write. The writer
// error must be preserved instead of being replaced by io.ErrShortWrite.
type streamErrWriter struct {
	n   int
	err error
}

func (w *streamErrWriter) Write(p []byte) (int, error) {
	if len(p) > w.n {
		return w.n, w.err
	}
	return len(p), w.err
}

// Every scalar branch of streamTo must report io.ErrShortWrite when the
// destination accepts fewer bytes than offered.
func TestStreamToShortWrite(t *testing.T) {
	t.Run("simple string reports short write", func(t *testing.T) {
		w := &streamErrWriter{n: 4}
		_, err, _ := streamTo(bufio.NewReader(strings.NewReader("+Hello word\r\n")), w)
		if !errors.Is(err, io.ErrShortWrite) {
			t.Fatalf("simple string: got %v, want io.ErrShortWrite (bytes silently lost)", err)
		}
	})
	t.Run("integer reports short write", func(t *testing.T) {
		w := &streamErrWriter{n: 4}
		_, err, _ := streamTo(bufio.NewReader(strings.NewReader(":1234567\r\n")), w)
		if !errors.Is(err, io.ErrShortWrite) {
			t.Fatalf("integer: got %v, want io.ErrShortWrite (bytes silently lost)", err)
		}
	})
	t.Run("writer error is preserved", func(t *testing.T) {
		want := errors.New("destination failed")
		w := &streamErrWriter{n: 4, err: want}
		_, err, _ := streamTo(bufio.NewReader(strings.NewReader("+Hello word\r\n")), w)
		if !errors.Is(err, want) {
			t.Fatalf("got %v, want the original writer error %v", err, want)
		}
	})
}

func TestReadRESP3NegativeMapLength(t *testing.T) {
	data := "%-1\r\n"
	for i := 1; i <= len(data); i++ {
		_, err := readNextMessage(bufio.NewReader(io.LimitReader(strings.NewReader(data), int64(i))))
		if i < len(data) {
			if err == nil {
				t.Fatalf("unexpected no error: %v", i)
			}
		} else {
			if err == nil || !strings.Contains(err.Error(), "negative array length") {
				t.Fatalf("expected negative array length error, got %v", err)
			}
		}
	}
}

func TestReadRESP3NegativeAttributeLength(t *testing.T) {
	for _, input := range []string{"|-1\r\n+OK\r\n", "%-2\r\n", "*-2\r\n"} {
		_, err := readNextMessage(bufio.NewReader(strings.NewReader(input)))
		if err == nil || !strings.Contains(err.Error(), "negative array length") {
			t.Fatalf("expected negative array length error for %q, got %v", input, err)
		}
	}
}

func TestReadBlobStringRejectsNegativeLength(t *testing.T) {
	for _, s := range []string{"$-2\r\n", "$-100\r\n"} {
		r := bufio.NewReader(strings.NewReader(s + strings.Repeat("x", 10)))
		if _, err := r.ReadByte(); err != nil { // consume the type byte
			t.Fatal(err)
		}
		if _, _, err := readB(r); err == nil {
			t.Errorf("readB(%q) accepted a negative length", s)
		}
	}
}
