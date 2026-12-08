package result

import (
	"fmt"
	"math/big"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

// Common PostgreSQL type OIDs.
const (
	OIDBool        uint32 = 16
	OIDBytea       uint32 = 17
	OIDInt8        uint32 = 20
	OIDInt2        uint32 = 21
	OIDInt4        uint32 = 23
	OIDText        uint32 = 25
	OIDFloat4      uint32 = 700
	OIDFloat8      uint32 = 701
	OIDVarchar     uint32 = 1043
	OIDDate        uint32 = 1082
	OIDTimestamp   uint32 = 1114
	OIDTimestamptz uint32 = 1184
	OIDNumeric     uint32 = 1700
	OIDUUID        uint32 = 2950
	OIDJSONB       uint32 = 3802
)

// Column describes a single column in a query result set.
type Column struct {
	Name     string
	TypeOID  uint32
	TypeSize int16
	TypeMod  int32
}

// ResultSet holds the columns, rows, and completion tag for a single SQL result.
type ResultSet struct {
	Columns    []Column
	Rows       [][]any
	CommandTag string
}

// PGError represents a structured PostgreSQL protocol error with a SQLSTATE code.
type PGError struct {
	Severity string
	Code     string
	Message  string
	Detail   string
	Hint     string
}

func (e *PGError) Error() string {
	if e.Code != "" {
		return fmt.Sprintf("%s (%s): %s", e.Severity, e.Code, e.Message)
	}
	return fmt.Sprintf("%s: %s", e.Severity, e.Message)
}

func NewError(code, message string) *PGError {
	return &PGError{
		Severity: "ERROR",
		Code:     code,
		Message:  message,
	}
}

func SyntaxError(msg string) *PGError          { return NewError("42601", msg) }
func FeatureNotSupported(msg string) *PGError  { return NewError("0A000", msg) }
func AuthError(msg string) *PGError            { return NewError("28P01", msg) }
func ConnectionLimitError(msg string) *PGError { return NewError("53300", msg) }
func QueryCanceledError(msg string) *PGError   { return NewError("57014", msg) }
func InternalError(msg string) *PGError        { return NewError("XX000", msg) }

// DefaultTypeSize returns the standard PostgreSQL typlen for common OIDs.
func DefaultTypeSize(oid uint32) int16 {
	switch oid {
	case OIDBool:
		return 1
	case OIDInt2:
		return 2
	case OIDInt4, OIDFloat4, OIDDate:
		return 4
	case OIDInt8, OIDFloat8, OIDTimestamp, OIDTimestamptz:
		return 8
	case OIDUUID:
		return 16
	default:
		return -1
	}
}

// FormatValue converts an internal Go value to its PostgreSQL text-protocol representation.
// A nil value returns nil (encoded as SQL NULL with length -1 in DataRow).
func FormatValue(v any) []byte {
	if v == nil {
		return nil
	}

	switch val := v.(type) {
	case []byte:
		return val
	case string:
		return []byte(val)
	case bool:
		if val {
			return []byte("t")
		}
		return []byte("f")
	case int:
		return []byte(strconv.Itoa(val))
	case int8:
		return []byte(strconv.FormatInt(int64(val), 10))
	case int16:
		return []byte(strconv.FormatInt(int64(val), 10))
	case int32:
		return []byte(strconv.FormatInt(int64(val), 10))
	case int64:
		return []byte(strconv.FormatInt(val, 10))
	case uint:
		return []byte(strconv.FormatUint(uint64(val), 10))
	case uint8:
		return []byte(strconv.FormatUint(uint64(val), 10))
	case uint16:
		return []byte(strconv.FormatUint(uint64(val), 10))
	case uint32:
		return []byte(strconv.FormatUint(uint64(val), 10))
	case uint64:
		return []byte(strconv.FormatUint(val, 10))
	case float32:
		return []byte(strconv.FormatFloat(float64(val), 'f', -1, 32))
	case float64:
		return []byte(strconv.FormatFloat(val, 'f', -1, 64))
	case pgtype.Numeric:
		if !val.Valid {
			return nil
		}
		if b, err := val.MarshalJSON(); err == nil {
			return b
		}
		return []byte(fmt.Sprint(val))
	case *pgtype.Numeric:
		if val == nil || !val.Valid {
			return nil
		}
		if b, err := val.MarshalJSON(); err == nil {
			return b
		}
		return []byte(fmt.Sprint(val))
	case *big.Rat:
		if val == nil {
			return nil
		}
		if val.IsInt() {
			return []byte(val.Num().String())
		}
		s := strings.TrimRight(val.FloatString(6), "0")
		if strings.HasSuffix(s, ".") {
			s += "00"
		} else if idx := strings.IndexByte(s, '.'); idx >= 0 && len(s)-idx-1 == 1 {
			s += "0"
		}
		return []byte(s)
	case time.Time:
		return []byte(val.Format("2006-01-02 15:04:05.999999-07"))
	case fmt.Stringer:
		return []byte(val.String())
	default:
		return []byte(fmt.Sprint(val))
	}
}
