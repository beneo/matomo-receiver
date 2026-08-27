package starrocks

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
)

// ReceiverTables names the six Primary Key tables written by one frozen
// receiver batch. Stream Load mode intentionally supports one database only.
type ReceiverTables struct {
	Action           string
	Visit            string
	Link             string
	Conversion       string
	ConversionUnique string
	ConversionItem   string
}

func (t ReceiverTables) ordered() []string {
	return []string{
		t.Action,
		t.Visit,
		t.Link,
		t.Conversion,
		t.ConversionUnique,
		t.ConversionItem,
	}
}

type schemaColumnContract struct {
	name       string
	dataType   string
	nullable   bool
	charLength int64
	precision  int64
	scale      int64
}

type receiverTableContract struct {
	table        string
	primaryKey   []string
	partitionKey []string
	columns      []schemaColumnContract
}

type receiverTableMetadata struct {
	model        string
	primaryKey   []string
	partitionKey []string
}

type receiverColumnMetadata struct {
	position   int
	defaultVal sql.NullString
	nullable   bool
	dataType   string
	charLength sql.NullInt64
	precision  sql.NullInt64
	scale      sql.NullInt64
	columnKey  string
}

// VerifyReceiverSchema fails before the HTTP listener starts when the live
// StarRocks metadata cannot accept the six complete frozen JSON payloads.
func VerifyReceiverSchema(
	ctx context.Context,
	db *sql.DB,
	database string,
	tables ReceiverTables,
) error {
	if db == nil {
		return fmt.Errorf("verify receiver schema: database connection is required")
	}
	if !sqlIdentifierPart.MatchString(database) {
		return fmt.Errorf("verify receiver schema: invalid database %q", database)
	}
	contracts, err := receiverSchemaContracts(tables)
	if err != nil {
		return fmt.Errorf("verify receiver schema: %w", err)
	}

	tableMetadata, err := loadReceiverTableMetadata(ctx, db, database, tables.ordered())
	if err != nil {
		return fmt.Errorf("verify receiver schema table metadata: %w", err)
	}
	columnMetadata, err := loadReceiverColumnMetadata(ctx, db, database, tables.ordered())
	if err != nil {
		return fmt.Errorf("verify receiver schema column metadata: %w", err)
	}
	if err := validateReceiverSchema(contracts, tableMetadata, columnMetadata); err != nil {
		return fmt.Errorf("verify receiver schema: %w", err)
	}
	return nil
}

func loadReceiverTableMetadata(
	ctx context.Context,
	db *sql.DB,
	database string,
	tables []string,
) (map[string]receiverTableMetadata, error) {
	query, args := receiverMetadataQuery(
		"SELECT TABLE_NAME, TABLE_MODEL, PRIMARY_KEY, PARTITION_KEY "+
			"FROM information_schema.tables_config "+
			"WHERE TABLE_SCHEMA = ? AND TABLE_NAME IN (%s) ORDER BY TABLE_NAME",
		database,
		tables,
	)
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	result := make(map[string]receiverTableMetadata, len(tables))
	for rows.Next() {
		var tableName, model, primaryKey, partitionKey string
		if err := rows.Scan(&tableName, &model, &primaryKey, &partitionKey); err != nil {
			return nil, err
		}
		if _, duplicate := result[tableName]; duplicate {
			return nil, fmt.Errorf("duplicate table metadata for %s", tableName)
		}
		parsedKey, err := parseMetadataPrimaryKey(primaryKey)
		if err != nil {
			return nil, fmt.Errorf("parse %s primary key: %w", tableName, err)
		}
		parsedPartitionKey, err := parseMetadataPrimaryKey(partitionKey)
		if err != nil {
			return nil, fmt.Errorf("parse %s partition key: %w", tableName, err)
		}
		result[tableName] = receiverTableMetadata{
			model:        strings.ToUpper(strings.TrimSpace(model)),
			primaryKey:   parsedKey,
			partitionKey: parsedPartitionKey,
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

func loadReceiverColumnMetadata(
	ctx context.Context,
	db *sql.DB,
	database string,
	tables []string,
) (map[string]map[string]receiverColumnMetadata, error) {
	query, args := receiverMetadataQuery(
		"SELECT TABLE_NAME, COLUMN_NAME, ORDINAL_POSITION, COLUMN_DEFAULT, IS_NULLABLE, "+
			"DATA_TYPE, CHARACTER_MAXIMUM_LENGTH, NUMERIC_PRECISION, NUMERIC_SCALE, COLUMN_KEY "+
			"FROM information_schema.columns "+
			"WHERE TABLE_SCHEMA = ? AND TABLE_NAME IN (%s) ORDER BY TABLE_NAME, ORDINAL_POSITION",
		database,
		tables,
	)
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	result := make(map[string]map[string]receiverColumnMetadata, len(tables))
	for rows.Next() {
		var (
			tableName  string
			columnName string
			position   int
			defaultVal sql.NullString
			nullable   string
			dataType   string
			charLength sql.NullInt64
			precision  sql.NullInt64
			scale      sql.NullInt64
			columnKey  string
		)
		if err := rows.Scan(
			&tableName,
			&columnName,
			&position,
			&defaultVal,
			&nullable,
			&dataType,
			&charLength,
			&precision,
			&scale,
			&columnKey,
		); err != nil {
			return nil, err
		}
		if result[tableName] == nil {
			result[tableName] = make(map[string]receiverColumnMetadata)
		}
		if _, duplicate := result[tableName][columnName]; duplicate {
			return nil, fmt.Errorf("duplicate column metadata for %s.%s", tableName, columnName)
		}
		isNullable, err := parseMetadataNullable(nullable)
		if err != nil {
			return nil, fmt.Errorf("parse %s.%s nullability: %w", tableName, columnName, err)
		}
		result[tableName][columnName] = receiverColumnMetadata{
			position:   position,
			defaultVal: defaultVal,
			nullable:   isNullable,
			dataType:   strings.ToLower(strings.TrimSpace(dataType)),
			charLength: charLength,
			precision:  precision,
			scale:      scale,
			columnKey:  strings.ToUpper(strings.TrimSpace(columnKey)),
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

func receiverMetadataQuery(format, database string, tables []string) (string, []any) {
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(tables)), ",")
	args := make([]any, 0, len(tables)+1)
	args = append(args, database)
	for _, table := range tables {
		args = append(args, table)
	}
	return fmt.Sprintf(format, placeholders), args
}

func validateReceiverSchema(
	contracts []receiverTableContract,
	tables map[string]receiverTableMetadata,
	columns map[string]map[string]receiverColumnMetadata,
) error {
	for _, contract := range contracts {
		table, exists := tables[contract.table]
		if !exists {
			return fmt.Errorf("missing table %s", contract.table)
		}
		if table.model != "PRIMARY_KEYS" {
			return fmt.Errorf("%s table model = %s, want PRIMARY_KEYS", contract.table, table.model)
		}
		if !slices.Equal(table.primaryKey, contract.primaryKey) {
			return fmt.Errorf(
				"%s primary key = (%s), want (%s)",
				contract.table,
				strings.Join(table.primaryKey, ", "),
				strings.Join(contract.primaryKey, ", "),
			)
		}
		if !slices.Equal(table.partitionKey, contract.partitionKey) {
			return fmt.Errorf(
				"%s partition key = (%s), want (%s)",
				contract.table,
				strings.Join(table.partitionKey, ", "),
				strings.Join(contract.partitionKey, ", "),
			)
		}

		actualColumns := columns[contract.table]
		if actualColumns == nil {
			return fmt.Errorf("missing columns for table %s", contract.table)
		}
		expectedColumns := make(map[string]schemaColumnContract, len(contract.columns))
		keySet := make(map[string]struct{}, len(contract.primaryKey))
		for _, key := range contract.primaryKey {
			keySet[key] = struct{}{}
		}
		for _, expected := range contract.columns {
			expectedColumns[expected.name] = expected
			actual, exists := actualColumns[expected.name]
			if !exists {
				return fmt.Errorf("%s missing column %s", contract.table, expected.name)
			}
			if actual.dataType != expected.dataType {
				return fmt.Errorf(
					"%s.%s data type = %s, want %s",
					contract.table,
					expected.name,
					actual.dataType,
					expected.dataType,
				)
			}
			if actual.nullable != expected.nullable {
				return fmt.Errorf(
					"%s.%s nullability = %s, want %s",
					contract.table,
					expected.name,
					metadataNullableName(actual.nullable),
					metadataNullableName(expected.nullable),
				)
			}
			if expected.charLength > 0 && (!actual.charLength.Valid || actual.charLength.Int64 < expected.charLength) {
				return fmt.Errorf(
					"%s.%s character capacity = %s, want at least %d",
					contract.table,
					expected.name,
					nullIntName(actual.charLength),
					expected.charLength,
				)
			}
			if expected.precision > 0 && !decimalCapacityCompatible(expected, actual) {
				return fmt.Errorf(
					"%s.%s decimal capacity = (%s,%s), want at least (%d,%d)",
					contract.table,
					expected.name,
					nullIntName(actual.precision),
					nullIntName(actual.scale),
					expected.precision,
					expected.scale,
				)
			}
			_, isKey := keySet[expected.name]
			if isKey && actual.columnKey != "PRI" {
				return fmt.Errorf("%s.%s column key = %q, want PRI", contract.table, expected.name, actual.columnKey)
			}
			if !isKey && actual.columnKey == "PRI" {
				return fmt.Errorf("%s.%s unexpectedly belongs to primary key", contract.table, expected.name)
			}
		}

		for name, actual := range actualColumns {
			if _, expected := expectedColumns[name]; expected {
				continue
			}
			if !actual.nullable && !actual.defaultVal.Valid {
				return fmt.Errorf("%s.%s required column not present in payload", contract.table, name)
			}
		}
	}
	return nil
}

func decimalCapacityCompatible(expected schemaColumnContract, actual receiverColumnMetadata) bool {
	if !actual.precision.Valid || !actual.scale.Valid {
		return false
	}
	return actual.scale.Int64 >= expected.scale &&
		actual.precision.Int64-actual.scale.Int64 >= expected.precision-expected.scale
}

func parseMetadataPrimaryKey(value string) ([]string, error) {
	trimmed := strings.TrimSpace(value)
	trimmed = strings.TrimPrefix(trimmed, "(")
	trimmed = strings.TrimSuffix(trimmed, ")")
	if trimmed == "" {
		return nil, nil
	}
	parts := strings.Split(trimmed, ",")
	result := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.Trim(strings.TrimSpace(part), "`")
		if !sqlIdentifierPart.MatchString(part) {
			return nil, fmt.Errorf("invalid column %q", part)
		}
		result = append(result, part)
	}
	return result, nil
}

func parseMetadataNullable(value string) (bool, error) {
	switch strings.ToUpper(strings.TrimSpace(value)) {
	case "YES":
		return true, nil
	case "NO":
		return false, nil
	default:
		return false, fmt.Errorf("unexpected value %q", value)
	}
}

func metadataNullableName(value bool) string {
	if value {
		return "NULL"
	}
	return "NOT NULL"
}

func nullIntName(value sql.NullInt64) string {
	if !value.Valid {
		return "NULL"
	}
	return fmt.Sprintf("%d", value.Int64)
}

func receiverSchemaContracts(tables ReceiverTables) ([]receiverTableContract, error) {
	names := tables.ordered()
	seen := make(map[string]struct{}, len(names))
	for _, name := range names {
		if !sqlIdentifierPart.MatchString(name) {
			return nil, fmt.Errorf("invalid receiver table %q", name)
		}
		if _, duplicate := seen[name]; duplicate {
			return nil, fmt.Errorf("duplicate receiver table %q", name)
		}
		seen[name] = struct{}{}
	}

	return []receiverTableContract{
		{
			table:      tables.Action,
			primaryKey: []string{"idaction"},
			columns: []schemaColumnContract{
				requiredColumn("idaction", "bigint"),
				optionalCharacterColumn("name", "varchar", 4096),
				requiredColumn("hash", "bigint"),
				optionalColumn("type", "tinyint"),
				optionalColumn("url_prefix", "tinyint"),
			},
		},
		{
			table:        tables.Visit,
			primaryKey:   []string{"idvisit", "visit_first_action_time"},
			partitionKey: []string{"visit_first_action_time"},
			columns:      visitSchemaColumns(),
		},
		{
			table:        tables.Link,
			primaryKey:   []string{"idlink_va", "server_time"},
			partitionKey: []string{"server_time"},
			columns:      linkSchemaColumns(),
		},
		{
			table:      tables.Conversion,
			primaryKey: []string{"idvisit", "idgoal", "buster"},
			columns:    conversionSchemaColumns(true),
		},
		{
			table:      tables.ConversionUnique,
			primaryKey: []string{"idsite", "idorder"},
			columns:    conversionSchemaColumns(false),
		},
		{
			table:      tables.ConversionItem,
			primaryKey: []string{"idvisit", "idorder", "idaction_sku"},
			columns: []schemaColumnContract{
				requiredColumn("idvisit", "bigint"),
				requiredCharacterColumn("idorder", "varchar", 100),
				requiredColumn("idaction_sku", "bigint"),
				requiredColumn("idsite", "int"),
				requiredCharacterColumn("idvisitor", "varchar", 16),
				requiredColumn("server_time", "datetime"),
				requiredColumn("idaction_name", "bigint"),
				requiredColumn("idaction_category", "bigint"),
				requiredColumn("idaction_category2", "bigint"),
				requiredColumn("idaction_category3", "bigint"),
				requiredColumn("idaction_category4", "bigint"),
				requiredColumn("idaction_category5", "bigint"),
				requiredColumn("price", "double"),
				requiredColumn("quantity", "int"),
				requiredColumn("deleted", "tinyint"),
			},
		},
	}, nil
}

func visitSchemaColumns() []schemaColumnContract {
	return []schemaColumnContract{
		requiredColumn("idvisit", "bigint"),
		requiredColumn("visit_first_action_time", "datetime"),
		requiredColumn("idsite", "int"),
		requiredCharacterColumn("idvisitor", "varchar", 16),
		requiredColumn("visit_last_action_time", "datetime"),
		requiredCharacterColumn("config_id", "varchar", 16),
		requiredCharacterColumn("location_ip", "varchar", 39),
		optionalColumn("profilable", "tinyint"),
		optionalCharacterColumn("user_id", "varchar", 200),
		optionalColumn("visit_goal_buyer", "tinyint"),
		optionalColumn("visit_goal_converted", "tinyint"),
		optionalColumn("visitor_returning", "tinyint"),
		optionalColumn("visitor_seconds_since_first", "int"),
		optionalColumn("visitor_seconds_since_order", "int"),
		requiredColumn("visitor_count_visits", "int"),
		optionalColumn("visit_entry_idaction_name", "bigint"),
		optionalColumn("visit_entry_idaction_url", "bigint"),
		optionalColumn("visit_exit_idaction_name", "bigint"),
		optionalColumn("visit_exit_idaction_url", "bigint"),
		optionalColumn("visit_total_actions", "int"),
		optionalColumn("visit_total_interactions", "int"),
		optionalColumn("visit_total_searches", "smallint"),
		optionalCharacterColumn("referer_keyword", "varchar", 255),
		optionalCharacterColumn("referer_name", "varchar", 255),
		optionalColumn("referer_type", "tinyint"),
		optionalCharacterColumn("referer_url", "varchar", 1500),
		optionalCharacterColumn("location_browser_lang", "varchar", 20),
		optionalCharacterColumn("config_browser_engine", "varchar", 10),
		optionalCharacterColumn("config_browser_name", "varchar", 40),
		optionalCharacterColumn("config_browser_version", "varchar", 20),
		optionalColumn("config_client_type", "tinyint"),
		optionalCharacterColumn("config_device_brand", "varchar", 100),
		optionalCharacterColumn("config_device_model", "varchar", 100),
		optionalColumn("config_device_type", "tinyint"),
		optionalCharacterColumn("config_os", "char", 3),
		optionalCharacterColumn("config_os_version", "varchar", 100),
		optionalColumn("visit_total_events", "int"),
		optionalCharacterColumn("visitor_localtime", "varchar", 8),
		optionalColumn("visitor_seconds_since_last", "int"),
		optionalCharacterColumn("config_resolution", "varchar", 18),
		optionalColumn("config_cookie", "tinyint"),
		optionalColumn("config_flash", "tinyint"),
		optionalColumn("config_java", "tinyint"),
		optionalColumn("config_pdf", "tinyint"),
		optionalColumn("config_quicktime", "tinyint"),
		optionalColumn("config_realplayer", "tinyint"),
		optionalColumn("config_silverlight", "tinyint"),
		optionalColumn("config_windowsmedia", "tinyint"),
		optionalCharacterColumn("ai_agent_name", "varchar", 40),
		requiredColumn("visit_total_time", "int"),
		optionalCharacterColumn("location_city", "varchar", 255),
		optionalCharacterColumn("location_country", "char", 3),
		optionalDecimalColumn("location_latitude", 9, 6),
		optionalDecimalColumn("location_longitude", 9, 6),
		optionalCharacterColumn("location_region", "char", 3),
		optionalColumn("last_idlink_va", "bigint"),
		optionalCharacterColumn("custom_dimension_1", "varchar", 255),
		optionalCharacterColumn("custom_dimension_2", "varchar", 255),
		optionalCharacterColumn("custom_dimension_3", "varchar", 255),
		optionalCharacterColumn("custom_dimension_4", "varchar", 255),
		optionalCharacterColumn("custom_dimension_5", "varchar", 255),
	}
}

func linkSchemaColumns() []schemaColumnContract {
	return []schemaColumnContract{
		requiredColumn("idlink_va", "bigint"),
		requiredColumn("server_time", "datetime"),
		requiredColumn("idsite", "int"),
		requiredCharacterColumn("idvisitor", "varchar", 16),
		requiredColumn("idvisit", "bigint"),
		optionalColumn("idaction_url_ref", "bigint"),
		optionalColumn("idaction_name_ref", "bigint"),
		optionalColumn("custom_float", "double"),
		optionalColumn("pageview_position", "int"),
		optionalCharacterColumn("idpageview", "char", 6),
		optionalColumn("idaction_name", "bigint"),
		optionalColumn("idaction_url", "bigint"),
		optionalCharacterColumn("search_cat", "varchar", 200),
		optionalColumn("search_count", "int"),
		optionalColumn("time_spent_ref_action", "int"),
		optionalColumn("idaction_product_cat", "bigint"),
		optionalColumn("idaction_product_cat2", "bigint"),
		optionalColumn("idaction_product_cat3", "bigint"),
		optionalColumn("idaction_product_cat4", "bigint"),
		optionalColumn("idaction_product_cat5", "bigint"),
		optionalColumn("idaction_product_name", "bigint"),
		optionalColumn("product_price", "double"),
		optionalColumn("idaction_product_sku", "bigint"),
		optionalColumn("idaction_event_action", "bigint"),
		optionalColumn("idaction_event_category", "bigint"),
		optionalColumn("idaction_content_interaction", "bigint"),
		optionalColumn("idaction_content_name", "bigint"),
		optionalColumn("idaction_content_piece", "bigint"),
		optionalColumn("idaction_content_target", "bigint"),
		optionalColumn("time_dom_completion", "int"),
		optionalColumn("time_dom_processing", "int"),
		optionalColumn("time_network", "int"),
		optionalColumn("time_on_load", "int"),
		optionalColumn("time_server", "int"),
		optionalColumn("time_transfer", "int"),
		optionalColumn("time_spent", "int"),
		optionalCharacterColumn("custom_dimension_1", "varchar", 255),
		optionalCharacterColumn("custom_dimension_2", "varchar", 255),
		optionalCharacterColumn("custom_dimension_3", "varchar", 255),
		optionalCharacterColumn("custom_dimension_4", "varchar", 255),
		optionalCharacterColumn("custom_dimension_5", "varchar", 255),
	}
}

func conversionSchemaColumns(standard bool) []schemaColumnContract {
	common := []schemaColumnContract{
		requiredColumn("idvisit", "bigint"),
		requiredColumn("idgoal", "int"),
		requiredColumn("buster", "bigint"),
		requiredColumn("idsite", "int"),
		requiredCharacterColumn("idvisitor", "varchar", 16),
		requiredColumn("server_time", "datetime"),
		optionalColumn("idaction_url", "bigint"),
		optionalColumn("idlink_va", "bigint"),
		optionalCharacterColumn("idorder", "varchar", 100),
		optionalColumn("items", "smallint"),
		requiredCharacterColumn("url", "varchar", 4096),
		optionalColumn("revenue", "float"),
		optionalColumn("revenue_shipping", "double"),
		optionalColumn("revenue_subtotal", "double"),
		optionalColumn("revenue_tax", "double"),
		optionalColumn("revenue_discount", "double"),
		optionalColumn("pageviews_before", "smallint"),
		optionalColumn("visitor_returning", "tinyint"),
		optionalColumn("visitor_seconds_since_first", "int"),
		optionalColumn("visitor_seconds_since_order", "int"),
		requiredColumn("visitor_count_visits", "int"),
		optionalCharacterColumn("referer_keyword", "varchar", 255),
		optionalCharacterColumn("referer_name", "varchar", 255),
		optionalColumn("referer_type", "tinyint"),
		optionalCharacterColumn("config_browser_name", "varchar", 40),
		optionalColumn("config_client_type", "tinyint"),
		optionalCharacterColumn("config_device_brand", "varchar", 100),
		optionalCharacterColumn("config_device_model", "varchar", 100),
		optionalColumn("config_device_type", "tinyint"),
		optionalCharacterColumn("location_city", "varchar", 255),
		optionalCharacterColumn("location_country", "char", 3),
		optionalDecimalColumn("location_latitude", 9, 6),
		optionalDecimalColumn("location_longitude", 9, 6),
		optionalCharacterColumn("location_region", "char", 3),
		optionalCharacterColumn("custom_dimension_1", "varchar", 255),
		optionalCharacterColumn("custom_dimension_2", "varchar", 255),
		optionalCharacterColumn("custom_dimension_3", "varchar", 255),
		optionalCharacterColumn("custom_dimension_4", "varchar", 255),
		optionalCharacterColumn("custom_dimension_5", "varchar", 255),
	}
	if standard {
		return common
	}

	unique := []schemaColumnContract{
		requiredColumn("idsite", "int"),
		requiredCharacterColumn("idorder", "varchar", 100),
	}
	for _, column := range common {
		if column.name == "idsite" || column.name == "idorder" {
			continue
		}
		unique = append(unique, column)
	}
	return unique
}

func requiredColumn(name, dataType string) schemaColumnContract {
	return schemaColumnContract{name: name, dataType: dataType}
}

func optionalColumn(name, dataType string) schemaColumnContract {
	return schemaColumnContract{name: name, dataType: dataType, nullable: true}
}

func requiredCharacterColumn(name, dataType string, length int64) schemaColumnContract {
	return schemaColumnContract{name: name, dataType: dataType, charLength: length}
}

func optionalCharacterColumn(name, dataType string, length int64) schemaColumnContract {
	return schemaColumnContract{name: name, dataType: dataType, nullable: true, charLength: length}
}

func optionalDecimalColumn(name string, precision, scale int64) schemaColumnContract {
	return schemaColumnContract{
		name:      name,
		dataType:  "decimal",
		nullable:  true,
		precision: precision,
		scale:     scale,
	}
}
