package result

import (
	"bytes"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgproto3"
)

func TestEncodeResultSetWithNulls(t *testing.T) {
	var buf bytes.Buffer
	rs := &ResultSet{
		Columns: []Column{
			{Name: "id", TypeOID: OIDInt8},
			{Name: "name", TypeOID: OIDText},
			{Name: "active", TypeOID: OIDBool},
		},
		Rows: [][]any{
			{int64(1), "Rahul", true},
			{int64(2), nil, false},
		},
		CommandTag: "SELECT 2",
	}

	if err := EncodeResultSet(&buf, rs); err != nil {
		t.Fatalf("EncodeResultSet() error: %v", err)
	}
	if err := EncodeReadyForQuery(&buf, 'I'); err != nil {
		t.Fatalf("EncodeReadyForQuery() error: %v", err)
	}

	frontend := pgproto3.NewFrontend(&buf, nil)

	// 1. RowDescription
	msg, err := frontend.Receive()
	if err != nil {
		t.Fatalf("receive RowDescription: %v", err)
	}
	rd, ok := msg.(*pgproto3.RowDescription)
	if !ok {
		t.Fatalf("expected RowDescription, got %T", msg)
	}
	if len(rd.Fields) != 3 || string(rd.Fields[0].Name) != "id" || rd.Fields[0].DataTypeOID != OIDInt8 {
		t.Fatalf("unexpected RowDescription fields: %+v", rd.Fields)
	}

	// 2. First DataRow
	msg, err = frontend.Receive()
	if err != nil {
		t.Fatalf("receive DataRow 1: %v", err)
	}
	dr1, ok := msg.(*pgproto3.DataRow)
	if !ok {
		t.Fatalf("expected DataRow, got %T", msg)
	}
	if string(dr1.Values[0]) != "1" || string(dr1.Values[1]) != "Rahul" || string(dr1.Values[2]) != "t" {
		t.Fatalf("unexpected DataRow 1 values: %q", dr1.Values)
	}

	// 3. Second DataRow with SQL NULL
	msg, err = frontend.Receive()
	if err != nil {
		t.Fatalf("receive DataRow 2: %v", err)
	}
	dr2, ok := msg.(*pgproto3.DataRow)
	if !ok {
		t.Fatalf("expected DataRow, got %T", msg)
	}
	if dr2.Values[1] != nil {
		t.Fatalf("expected nil (SQL NULL) for column 1, got %q", dr2.Values[1])
	}
	if string(dr2.Values[2]) != "f" {
		t.Fatalf("expected 'f' for false bool, got %q", dr2.Values[2])
	}

	// 4. CommandComplete
	msg, err = frontend.Receive()
	if err != nil {
		t.Fatalf("receive CommandComplete: %v", err)
	}
	cc, ok := msg.(*pgproto3.CommandComplete)
	if !ok || string(cc.CommandTag) != "SELECT 2" {
		t.Fatalf("unexpected CommandComplete: %+v", msg)
	}

	// 5. ReadyForQuery
	msg, err = frontend.Receive()
	if err != nil {
		t.Fatalf("receive ReadyForQuery: %v", err)
	}
	rfq, ok := msg.(*pgproto3.ReadyForQuery)
	if !ok || rfq.TxStatus != 'I' {
		t.Fatalf("unexpected ReadyForQuery: %+v", msg)
	}
}

func TestEncodeError(t *testing.T) {
	var buf bytes.Buffer
	if err := EncodeError(&buf, SyntaxError("unexpected token")); err != nil {
		t.Fatalf("EncodeError() error: %v", err)
	}
	if err := EncodeError(&buf, errors.New("boom")); err != nil {
		t.Fatalf("EncodeError(generic) error: %v", err)
	}

	frontend := pgproto3.NewFrontend(&buf, nil)

	msg, err := frontend.Receive()
	if err != nil {
		t.Fatalf("receive ErrorResponse 1: %v", err)
	}
	er1 := msg.(*pgproto3.ErrorResponse)
	if er1.Code != "42601" || er1.Message != "unexpected token" {
		t.Fatalf("unexpected ErrorResponse 1: %+v", er1)
	}

	msg, err = frontend.Receive()
	if err != nil {
		t.Fatalf("receive ErrorResponse 2: %v", err)
	}
	er2 := msg.(*pgproto3.ErrorResponse)
	if er2.Code != "XX000" || er2.Message != "boom" {
		t.Fatalf("unexpected ErrorResponse 2: %+v", er2)
	}
}
