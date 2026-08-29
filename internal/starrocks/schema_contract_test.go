package starrocks

import (
	"database/sql/driver"
	"slices"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

type schemaTableMetadata struct {
	name         string
	model        string
	primaryKey   string
	partitionKey string
}

type schemaColumnMetadata struct {
	table      string
	name       string
	position   int
	defaultVal driver.Value
	nullable   string
	dataType   string
	charLength driver.Value
	precision  driver.Value
	scale      driver.Value
	columnKey  string
}

func TestVerifyReceiverSchemaAcceptsCurrentSixTableContract(t *testing.T) {
	tables := testReceiverTables()
	metadata := receiverSchemaMetadataFixture(t, tables)

	err := verifyReceiverSchemaWithFixture(t, tables, metadata)
	if err != nil {
		t.Fatalf("VerifyReceiverSchema: %v", err)
	}
}

func TestVerifyReceiverSchemaAcceptsBusterCapacityForPHPUnsignedInt(t *testing.T) {
	tables := testReceiverTables()
	metadata := receiverSchemaMetadataFixture(t, tables)
	findSchemaColumn(t, &metadata, tables.Conversion, "buster").dataType = "bigint"
	findSchemaColumn(t, &metadata, tables.ConversionUnique, "buster").dataType = "bigint"

	err := verifyReceiverSchemaWithFixture(t, tables, metadata)
	if err != nil {
		t.Fatalf("VerifyReceiverSchema rejected BIGINT buster required by PHP unsigned 32-bit values: %v", err)
	}
}

func TestVerifyReceiverSchemaRejectsIncompatibleMetadata(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(*receiverSchemaMetadata)
		wantErr string
	}{
		{
			name: "wrong table model",
			mutate: func(metadata *receiverSchemaMetadata) {
				metadata.tables[0].model = "DUP_KEYS"
			},
			wantErr: "table model",
		},
		{
			name: "wrong primary key order",
			mutate: func(metadata *receiverSchemaMetadata) {
				for i := range metadata.tables {
					if metadata.tables[i].name == "matomo_log_visit" {
						metadata.tables[i].primaryKey = "visit_first_action_time, idvisit"
					}
				}
			},
			wantErr: "primary key",
		},
		{
			name: "wrong partition key",
			mutate: func(metadata *receiverSchemaMetadata) {
				for index := range metadata.tables {
					if metadata.tables[index].name == "matomo_log_visit" {
						metadata.tables[index].partitionKey = "server_time"
					}
				}
			},
			wantErr: "partition key",
		},
		{
			name: "missing payload column",
			mutate: func(metadata *receiverSchemaMetadata) {
				metadata.columns = deleteSchemaColumn(metadata.columns, "matomo_log_action", "hash")
			},
			wantErr: "missing column",
		},
		{
			name: "incompatible base type",
			mutate: func(metadata *receiverSchemaMetadata) {
				column := findSchemaColumn(t, metadata, "matomo_log_action", "hash")
				column.dataType = "int"
			},
			wantErr: "data type",
		},
		{
			name: "short character capacity",
			mutate: func(metadata *receiverSchemaMetadata) {
				column := findSchemaColumn(t, metadata, "matomo_log_action", "name")
				column.charLength = int64(255)
			},
			wantErr: "character capacity",
		},
		{
			name: "nullable payload made non nullable",
			mutate: func(metadata *receiverSchemaMetadata) {
				column := findSchemaColumn(t, metadata, "matomo_log_link_visit_action", "time_spent")
				column.nullable = "NO"
			},
			wantErr: "nullability",
		},
		{
			name: "unexpected required column without default",
			mutate: func(metadata *receiverSchemaMetadata) {
				metadata.columns = append(metadata.columns, schemaColumnMetadata{
					table:     "matomo_log_action",
					name:      "required_extension",
					position:  6,
					nullable:  "NO",
					dataType:  "int",
					columnKey: "",
				})
			},
			wantErr: "required column not present in payload",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			tables := testReceiverTables()
			metadata := receiverSchemaMetadataFixture(t, tables)
			test.mutate(&metadata)
			err := verifyReceiverSchemaWithFixture(t, tables, metadata)
			if err == nil || !strings.Contains(err.Error(), test.wantErr) {
				t.Fatalf("error = %v, want substring %q", err, test.wantErr)
			}
		})
	}
}

func TestReceiverSchemaContractMatchesFrozenPayloadsAndCurrentKeys(t *testing.T) {
	tables := testReceiverTables()
	contracts, err := receiverSchemaContracts(tables)
	if err != nil {
		t.Fatalf("receiverSchemaContracts: %v", err)
	}

	wantKeys := map[string][]string{
		tables.Action:           {"idaction"},
		tables.Visit:            {"idvisit", "visit_first_action_time"},
		tables.Link:             {"idlink_va", "server_time"},
		tables.Conversion:       {"idvisit", "idgoal", "buster"},
		tables.ConversionUnique: {"idsite", "idorder"},
		tables.ConversionItem:   {"idvisit", "idorder", "idaction_sku"},
	}
	payloads := map[string]map[string]any{
		tables.Action:           streamActionRows([]actionRow{{}})[0],
		tables.Visit:            streamVisitRows([]visitRow{{}})[0],
		tables.Link:             streamLinkRows([]linkRow{{}})[0],
		tables.Conversion:       streamConversionRows([]ConversionRow{{}})[0],
		tables.ConversionUnique: streamConversionUniqueRows([]ConversionRow{{IDOrder: "order"}})[0],
		tables.ConversionItem:   streamConversionItemRows([]ConversionItemRow{{}})[0],
	}

	for _, contract := range contracts {
		if got, want := strings.Join(contract.primaryKey, ","), strings.Join(wantKeys[contract.table], ","); got != want {
			t.Errorf("%s primary key = %q, want %q", contract.table, got, want)
		}
		wantColumns := make([]string, 0, len(payloads[contract.table]))
		for name := range payloads[contract.table] {
			if name != "__op" {
				wantColumns = append(wantColumns, name)
			}
		}
		gotColumns := make([]string, 0, len(contract.columns))
		for _, column := range contract.columns {
			if strings.HasSuffix(column.name, "_date") {
				t.Errorf("%s contract contains obsolete date extension %q", contract.table, column.name)
			}
			gotColumns = append(gotColumns, column.name)
		}
		slices.Sort(gotColumns)
		slices.Sort(wantColumns)
		if strings.Join(gotColumns, "\x00") != strings.Join(wantColumns, "\x00") {
			t.Errorf("%s contract/payload columns differ\n got: %v\nwant: %v", contract.table, gotColumns, wantColumns)
		}
	}
}

type receiverSchemaMetadata struct {
	tables  []schemaTableMetadata
	columns []schemaColumnMetadata
}

func receiverSchemaMetadataFixture(t *testing.T, tables ReceiverTables) receiverSchemaMetadata {
	t.Helper()
	contracts, err := receiverSchemaContracts(tables)
	if err != nil {
		t.Fatalf("receiverSchemaContracts: %v", err)
	}
	metadata := receiverSchemaMetadata{}
	for _, contract := range contracts {
		metadata.tables = append(metadata.tables, schemaTableMetadata{
			name:         contract.table,
			model:        "PRIMARY_KEYS",
			primaryKey:   strings.Join(contract.primaryKey, ", "),
			partitionKey: testPartitionKey(contract.table, tables),
		})
		keySet := make(map[string]struct{}, len(contract.primaryKey))
		for _, key := range contract.primaryKey {
			keySet[key] = struct{}{}
		}
		for index, contractColumn := range contract.columns {
			column := schemaColumnMetadata{
				table:     contract.table,
				name:      contractColumn.name,
				position:  index + 1,
				nullable:  "NO",
				dataType:  contractColumn.dataType,
				columnKey: "",
			}
			if contractColumn.nullable {
				column.nullable = "YES"
			}
			if contractColumn.charLength > 0 {
				column.charLength = contractColumn.charLength
			}
			if contractColumn.precision > 0 {
				column.precision = contractColumn.precision
				column.scale = contractColumn.scale
			}
			if _, isKey := keySet[contractColumn.name]; isKey {
				column.columnKey = "PRI"
			}
			metadata.columns = append(metadata.columns, column)
		}
	}
	return metadata
}

func verifyReceiverSchemaWithFixture(
	t *testing.T,
	tables ReceiverTables,
	metadata receiverSchemaMetadata,
) error {
	t.Helper()
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	tableRows := sqlmock.NewRows([]string{"TABLE_NAME", "TABLE_MODEL", "PRIMARY_KEY", "PARTITION_KEY"})
	for _, table := range metadata.tables {
		tableRows.AddRow(table.name, table.model, table.primaryKey, table.partitionKey)
	}
	columnRows := sqlmock.NewRows([]string{
		"TABLE_NAME", "COLUMN_NAME", "ORDINAL_POSITION", "COLUMN_DEFAULT", "IS_NULLABLE",
		"DATA_TYPE", "CHARACTER_MAXIMUM_LENGTH", "NUMERIC_PRECISION", "NUMERIC_SCALE", "COLUMN_KEY",
	})
	for _, column := range metadata.columns {
		columnRows.AddRow(
			column.table,
			column.name,
			column.position,
			column.defaultVal,
			column.nullable,
			column.dataType,
			column.charLength,
			column.precision,
			column.scale,
			column.columnKey,
		)
	}

	tableArgs := []driver.Value{"matomo"}
	for _, table := range tables.ordered() {
		tableArgs = append(tableArgs, table)
	}
	mock.ExpectQuery("FROM information_schema\\.tables_config").
		WithArgs(tableArgs...).
		WillReturnRows(tableRows)
	mock.ExpectQuery("FROM information_schema\\.columns").
		WithArgs(tableArgs...).
		WillReturnRows(columnRows)

	err = VerifyReceiverSchema(t.Context(), db, "matomo", tables)
	if expectationsErr := mock.ExpectationsWereMet(); expectationsErr != nil {
		t.Fatalf("sql expectations: %v", expectationsErr)
	}
	return err
}

func testPartitionKey(table string, tables ReceiverTables) string {
	switch table {
	case tables.Visit:
		return "visit_first_action_time"
	case tables.Link:
		return "server_time"
	default:
		return ""
	}
}

func testReceiverTables() ReceiverTables {
	return ReceiverTables{
		Action:           "matomo_log_action",
		Visit:            "matomo_log_visit",
		Link:             "matomo_log_link_visit_action",
		Conversion:       "matomo_log_conversion",
		ConversionUnique: "matomo_log_conversion_unique",
		ConversionItem:   "matomo_log_conversion_item",
	}
}

func deleteSchemaColumn(columns []schemaColumnMetadata, table, name string) []schemaColumnMetadata {
	result := make([]schemaColumnMetadata, 0, len(columns)-1)
	for _, column := range columns {
		if column.table == table && column.name == name {
			continue
		}
		result = append(result, column)
	}
	return result
}

func findSchemaColumn(
	t *testing.T,
	metadata *receiverSchemaMetadata,
	table string,
	name string,
) *schemaColumnMetadata {
	t.Helper()
	for index := range metadata.columns {
		column := &metadata.columns[index]
		if column.table == table && column.name == name {
			return column
		}
	}
	t.Fatalf("fixture column %s.%s not found", table, name)
	return nil
}
