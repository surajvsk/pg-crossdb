package result

import (
	"errors"
	"fmt"
	"io"

	"github.com/jackc/pgx/v5/pgproto3"
)

// BuildRowDescription constructs a pgproto3.RowDescription from Columns.
func BuildRowDescription(cols []Column) *pgproto3.RowDescription {
	fields := make([]pgproto3.FieldDescription, len(cols))
	for i, col := range cols {
		oid := col.TypeOID
		if oid == 0 {
			oid = OIDText
		}
		size := col.TypeSize
		if size == 0 {
			size = DefaultTypeSize(oid)
		}
		mod := col.TypeMod
		if mod == 0 {
			mod = -1
		}
		fields[i] = pgproto3.FieldDescription{
			Name:                 []byte(col.Name),
			TableOID:             0,
			TableAttributeNumber: 0,
			DataTypeOID:          oid,
			DataTypeSize:         size,
			TypeModifier:         mod,
			Format:               pgproto3.TextFormat,
		}
	}
	return &pgproto3.RowDescription{Fields: fields}
}

// EncodeRowDescription writes only the RowDescription (or NoData if no columns) for Extended Query Describe.
func EncodeRowDescription(w io.Writer, cols []Column) error {
	var (
		buf []byte
		err error
	)
	if len(cols) == 0 {
		buf, err = (&pgproto3.NoData{}).Encode(nil)
	} else {
		buf, err = BuildRowDescription(cols).Encode(nil)
	}
	if err != nil {
		return fmt.Errorf("encode RowDescription/NoData: %w", err)
	}
	_, err = w.Write(buf)
	return err
}

// EncodeDataRowsAndComplete writes DataRow messages and CommandComplete (used by Extended Query Execute).
func EncodeDataRowsAndComplete(w io.Writer, rs *ResultSet) error {
	if rs == nil {
		return EncodeEmptyQuery(w)
	}

	var (
		buf []byte
		err error
	)
	if len(rs.Columns) > 0 {
		for _, row := range rs.Rows {
			values := make([][]byte, len(rs.Columns))
			for i := range rs.Columns {
				if i < len(row) {
					values[i] = FormatValue(row[i])
				}
			}
			buf, err = (&pgproto3.DataRow{Values: values}).Encode(buf)
			if err != nil {
				return fmt.Errorf("encode DataRow: %w", err)
			}
		}
	}

	tag := rs.CommandTag
	if tag == "" {
		tag = fmt.Sprintf("SELECT %d", len(rs.Rows))
	}
	buf, err = (&pgproto3.CommandComplete{CommandTag: []byte(tag)}).Encode(buf)
	if err != nil {
		return fmt.Errorf("encode CommandComplete: %w", err)
	}
	_, err = w.Write(buf)
	return err
}

// EncodeResultSet writes RowDescription (if columns exist), DataRow messages,
// and CommandComplete to w using the PostgreSQL v3 wire protocol.
func EncodeResultSet(w io.Writer, rs *ResultSet) error {
	if rs == nil {
		return EncodeEmptyQuery(w)
	}

	var buf []byte

	if len(rs.Columns) > 0 {
		var err error
		buf, err = BuildRowDescription(rs.Columns).Encode(buf)
		if err != nil {
			return fmt.Errorf("encode RowDescription: %w", err)
		}

		for _, row := range rs.Rows {
			values := make([][]byte, len(rs.Columns))
			for i := range rs.Columns {
				if i < len(row) {
					values[i] = FormatValue(row[i])
				}
			}
			buf, err = (&pgproto3.DataRow{Values: values}).Encode(buf)
			if err != nil {
				return fmt.Errorf("encode DataRow: %w", err)
			}
		}
	}

	tag := rs.CommandTag
	if tag == "" {
		tag = fmt.Sprintf("SELECT %d", len(rs.Rows))
	}
	var err error
	buf, err = (&pgproto3.CommandComplete{CommandTag: []byte(tag)}).Encode(buf)
	if err != nil {
		return fmt.Errorf("encode CommandComplete: %w", err)
	}

	_, err = w.Write(buf)
	return err
}

// EncodeEmptyQuery writes an EmptyQueryResponse message.
func EncodeEmptyQuery(w io.Writer) error {
	buf, err := (&pgproto3.EmptyQueryResponse{}).Encode(nil)
	if err != nil {
		return fmt.Errorf("encode EmptyQueryResponse: %w", err)
	}
	_, err = w.Write(buf)
	return err
}

// EncodeError writes a PostgreSQL ErrorResponse message for err.
func EncodeError(w io.Writer, err error) error {
	var pgErr *PGError
	if !errors.As(err, &pgErr) {
		pgErr = InternalError(err.Error())
	}

	sev := pgErr.Severity
	if sev == "" {
		sev = "ERROR"
	}
	code := pgErr.Code
	if code == "" {
		code = "XX000"
	}

	msg := &pgproto3.ErrorResponse{
		Severity:            sev,
		SeverityUnlocalized: sev,
		Code:                code,
		Message:             pgErr.Message,
		Detail:              pgErr.Detail,
		Hint:                pgErr.Hint,
	}
	buf, encErr := msg.Encode(nil)
	if encErr != nil {
		return fmt.Errorf("encode ErrorResponse: %w", encErr)
	}
	_, writeErr := w.Write(buf)
	return writeErr
}

// EncodeReadyForQuery writes a ReadyForQuery message ('I' = idle).
func EncodeReadyForQuery(w io.Writer, txStatus byte) error {
	if txStatus == 0 {
		txStatus = 'I'
	}
	buf, err := (&pgproto3.ReadyForQuery{TxStatus: txStatus}).Encode(nil)
	if err != nil {
		return fmt.Errorf("encode ReadyForQuery: %w", err)
	}
	_, err = w.Write(buf)
	return err
}
