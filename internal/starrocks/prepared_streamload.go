package starrocks

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"golang.org/x/sync/errgroup"

	"github.com/beneo/matomo-receiver/internal/cache"
	apperrors "github.com/beneo/matomo-receiver/internal/errors"
	"github.com/beneo/matomo-receiver/internal/obs"
)

type fixedStreamWrite struct {
	writeType   string
	table       string
	label       string
	body        []byte
	rowCount    int
	rowEventIDs [][]string
	done        atomic.Bool
	attempts    atomic.Int64
}

func (p *preparedMultiTableBatch) freezeStreamLoads() error {
	if p == nil || p.sink == nil || p.sink.streamClient == nil {
		return nil
	}
	p.useStreamLoad = true
	batchID := uuid.NewString()
	p.batchID = batchID
	specs := []struct {
		writeType   string
		table       string
		rows        []map[string]any
		rowEventIDs [][]string
	}{
		{"action", p.sink.logActionTable, streamActionRows(p.actionRows), p.actionRowEventIDs},
		{"visit", p.sink.logVisitTable, streamVisitRows(p.visitRows), p.visitRowEventIDs},
		{"link", p.sink.logLinkTable, streamLinkRows(p.linkRows), p.linkRowEventIDs},
	}
	if p.sink.conversionWriter != nil {
		uniqueEventIDs, err := conversionUniqueEventIDs(p.conversionRows, p.conversionRowEventIDs)
		if err != nil {
			return err
		}
		specs = append(specs,
			struct {
				writeType   string
				table       string
				rows        []map[string]any
				rowEventIDs [][]string
			}{"conversion", p.sink.conversionWriter.logConversionTable, streamConversionRows(p.conversionRows), p.conversionRowEventIDs},
			struct {
				writeType   string
				table       string
				rows        []map[string]any
				rowEventIDs [][]string
			}{"conversion_unique", p.sink.conversionWriter.logConversionOrderTable, streamConversionUniqueRows(p.conversionRows), uniqueEventIDs},
			struct {
				writeType   string
				table       string
				rows        []map[string]any
				rowEventIDs [][]string
			}{"conversion_item", p.sink.conversionWriter.logConversionItemTable, streamConversionItemRows(p.conversionItemRows), p.conversionItemEventIDs},
		)
	}
	p.streamWrites = make([]*fixedStreamWrite, 0, len(specs))
	recoveryWrites := make([]recoveryStreamWrite, 0, len(specs))
	for _, spec := range specs {
		if len(spec.rows) == 0 {
			if len(spec.rowEventIDs) != 0 {
				return fmt.Errorf("empty %s stream payload has row attribution", spec.writeType)
			}
			recoveryWrites = append(recoveryWrites, recoveryStreamWrite{
				WriteType: spec.writeType,
				Table:     spec.table,
				Empty:     true,
			})
			continue
		}
		if err := validateRowEventIDs(spec.writeType, len(spec.rows), spec.rowEventIDs, p.eventIDs); err != nil {
			return err
		}
		body, err := json.Marshal(spec.rows)
		if err != nil {
			return fmt.Errorf("marshal %s stream payload: %w", spec.writeType, err)
		}
		fixed := &fixedStreamWrite{
			writeType:   spec.writeType,
			table:       spec.table,
			label:       fmt.Sprintf("matomo_receiver_%s_%s", batchID, spec.writeType),
			body:        body,
			rowCount:    len(spec.rows),
			rowEventIDs: cloneRowEventIDs(spec.rowEventIDs),
		}
		p.streamWrites = append(p.streamWrites, fixed)
		recoveryWrites = append(recoveryWrites, recoveryStreamWrite{
			WriteType:   fixed.writeType,
			Table:       fixed.table,
			Label:       fixed.label,
			Body:        append([]byte(nil), fixed.body...),
			RowCount:    fixed.rowCount,
			RowEventIDs: cloneRowEventIDs(fixed.rowEventIDs),
		})
	}
	actionPublication := cache.StatePublication{}
	if p.sink.actionCache != nil {
		actionPublication = p.sink.actionCache.StatePublication(p.publishActionEntries)
	}
	visitPublication := cache.StatePublication{}
	if p.visitBatch != nil {
		var err error
		visitPublication, err = p.visitBatch.StatePublication()
		if err != nil {
			return err
		}
	}
	p.statePublication = cache.MergeStatePublications(actionPublication, visitPublication)
	if p.sink.recoveryStore != nil {
		p.recoveryRecord = &batchRecoveryRecord{
			Version:     batchRecoveryVersion,
			BatchID:     batchID,
			CreatedAt:   time.Now().UTC(),
			HitCount:    p.hitCount,
			EventIDs:    append([]string(nil), p.eventIDs...),
			Writes:      recoveryWrites,
			Publication: p.statePublication,
		}
		if err := p.sink.validateRecoveryRecord(p.recoveryRecord, nil); err != nil {
			return err
		}
	}
	return nil
}

func conversionUniqueEventIDs(rows []ConversionRow, rowEventIDs [][]string) ([][]string, error) {
	if len(rows) != len(rowEventIDs) {
		return nil, fmt.Errorf("conversion row attribution count = %d, want %d", len(rowEventIDs), len(rows))
	}
	result := make([][]string, 0, len(rows))
	for index, row := range rows {
		if row.Mutation == mutationDelete || row.IDOrder == "" {
			continue
		}
		result = append(result, append([]string(nil), rowEventIDs[index]...))
	}
	return result, nil
}

func cloneRowEventIDs(source [][]string) [][]string {
	cloned := make([][]string, len(source))
	for index := range source {
		cloned[index] = append([]string(nil), source[index]...)
	}
	return cloned
}

func validateRowEventIDs(writeType string, rowCount int, rowEventIDs [][]string, batchEventIDs []string) error {
	if len(rowEventIDs) != rowCount {
		return fmt.Errorf("%s row attribution count = %d, want %d", writeType, len(rowEventIDs), rowCount)
	}
	known := make(map[string]struct{}, len(batchEventIDs))
	for _, eventID := range batchEventIDs {
		known[eventID] = struct{}{}
	}
	for rowIndex, eventIDs := range rowEventIDs {
		if len(eventIDs) == 0 {
			return fmt.Errorf("%s row %d has no source event", writeType, rowIndex)
		}
		seen := make(map[string]struct{}, len(eventIDs))
		for _, eventID := range eventIDs {
			if eventID == "" {
				return fmt.Errorf("%s row %d has an empty source event", writeType, rowIndex)
			}
			if _, exists := known[eventID]; !exists {
				return fmt.Errorf("%s row %d references event %q outside the batch", writeType, rowIndex, eventID)
			}
			if _, duplicate := seen[eventID]; duplicate {
				return fmt.Errorf("%s row %d repeats source event %q", writeType, rowIndex, eventID)
			}
			seen[eventID] = struct{}{}
		}
	}
	return nil
}

func (p *preparedMultiTableBatch) writeStreamLoads(ctx context.Context) error {
	var group errgroup.Group
	for _, fixed := range p.streamWrites {
		if fixed.done.Load() {
			continue
		}
		write := fixed
		group.Go(func() error {
			attempt := write.attempts.Add(1)
			started := time.Now()
			response, err := p.sink.streamClient.Load(ctx, write.table, write.body, WithLabel(write.label))
			if err != nil {
				if response != nil && response.NumberFilteredRows > 0 {
					obs.ObserveUnexpectedFilteredRows(write.writeType, response.NumberFilteredRows)
				}
				obs.ObserveStreamLoad(
					write.writeType,
					streamLoadErrorMetricResult(response),
					attempt > 1,
					write.rowCount,
					time.Since(started),
				)
				return p.fixedStreamLoadError(ctx, write, attempt, response, err)
			}
			if response == nil {
				obs.ObserveStreamLoad(write.writeType, "invalid_response", attempt > 1, write.rowCount, time.Since(started))
				return p.fixedStreamLoadError(
					ctx,
					write,
					attempt,
					nil,
					fmt.Errorf("stream load returned no response"),
				)
			}
			if response.Status == "Success" &&
				(response.NumberTotalRows != int64(write.rowCount) || response.NumberLoadedRows != int64(write.rowCount)) {
				obs.ObserveStreamLoad(write.writeType, "row_count_mismatch", attempt > 1, write.rowCount, time.Since(started))
				return p.fixedStreamLoadError(ctx, write, attempt, response, fmt.Errorf(
					"stream load row count mismatch: total=%d loaded=%d expected=%d",
					response.NumberTotalRows,
					response.NumberLoadedRows,
					write.rowCount,
				))
			}
			obs.ObserveStreamLoad(
				write.writeType,
				streamLoadTerminalMetricResult(response),
				attempt > 1,
				write.rowCount,
				time.Since(started),
			)
			if p.sink.recoveryStore != nil {
				if err := p.sink.recoveryStore.markDone(ctx, p.batchID, write.writeType); err != nil {
					return err
				}
			}
			write.done.Store(true)
			return nil
		})
	}
	return group.Wait()
}

func (p *preparedMultiTableBatch) fixedStreamLoadError(
	ctx context.Context,
	write *fixedStreamWrite,
	attempt int64,
	response *StreamLoadResponse,
	cause error,
) error {
	result := apperrors.WrapRetryable(cause, apperrors.CodeStreamLoad, "fixed Stream Load write failed").
		WithContext("batch_id", p.batchID).
		WithContext("write_type", write.writeType).
		WithContext("table", write.table).
		WithContext("attempt", attempt).
		WithContext("row_count", write.rowCount).
		WithContext("label", write.label).
		WithContext("event_ids", flattenRowEventIDs(write.rowEventIDs))
	if response == nil {
		return result
	}
	result.WithContext("status", response.Status).
		WithContext("message", response.Message).
		WithContext("total_rows", response.NumberTotalRows).
		WithContext("loaded_rows", response.NumberLoadedRows).
		WithContext("filtered_rows", response.NumberFilteredRows).
		WithContext("error_url", response.ErrorURL)
	if response.NumberFilteredRows <= 0 {
		return result
	}
	if response.ErrorURL == "" {
		return result.WithContext("rejection_mapping", "unavailable")
	}
	rejectedRows, err := p.sink.streamClient.fetchRejectedRows(ctx, response.ErrorURL)
	if err != nil {
		return result.WithContext("rejection_mapping", "error").
			WithContext("error_log_fetch_error", err.Error())
	}
	attribution, err := attributeRejectedRows(write.writeType, write.body, write.rowEventIDs, rejectedRows)
	if err != nil {
		return result.WithContext("rejection_mapping", "error").
			WithContext("row_mapping_error", err.Error())
	}
	if int64(len(rejectedRows)) != response.NumberFilteredRows && isExactRejectionMapping(attribution.mapping) {
		attribution.mapping = "partial"
	}
	return result.WithContext("rejection_mapping", attribution.mapping).
		WithContext("rejected_row_indexes_zero_based", attribution.rowIndexes).
		WithContext("rejected_row_sha256", attribution.rowHashes).
		WithContext("rejected_event_ids", attribution.eventIDs)
}

type rejectedRowAttribution struct {
	mapping    string
	rowIndexes []int
	rowHashes  []string
	eventIDs   []string
}

func attributeRejectedRows(
	writeType string,
	fixedBody []byte,
	rowEventIDs [][]string,
	rejectedRows []json.RawMessage,
) (rejectedRowAttribution, error) {
	var fixedRows []json.RawMessage
	if err := json.Unmarshal(fixedBody, &fixedRows); err != nil {
		return rejectedRowAttribution{}, fmt.Errorf("decode fixed payload: %w", err)
	}
	if len(fixedRows) != len(rowEventIDs) {
		return rejectedRowAttribution{}, fmt.Errorf(
			"fixed row count %d differs from attribution count %d",
			len(fixedRows),
			len(rowEventIDs),
		)
	}
	indexesByCanonicalRow := make(map[string][]int, len(fixedRows))
	primaryKeyContract, hasPrimaryKeyContract := rejectedRowPrimaryKeyContracts[writeType]
	indexesByPrimaryKey := make(map[string][]int, len(fixedRows))
	for index, row := range fixedRows {
		canonical, err := canonicalJSON(row)
		if err != nil {
			return rejectedRowAttribution{}, fmt.Errorf("canonicalize fixed row %d: %w", index, err)
		}
		indexesByCanonicalRow[canonical] = append(indexesByCanonicalRow[canonical], index)
		if hasPrimaryKeyContract {
			key, complete, err := fixedRowPrimaryKey(row, primaryKeyContract.columnNames)
			if err != nil {
				return rejectedRowAttribution{}, fmt.Errorf("read fixed row %d primary key: %w", index, err)
			}
			if complete {
				indexesByPrimaryKey[key] = append(indexesByPrimaryKey[key], index)
			}
		}
	}
	result := rejectedRowAttribution{mapping: "exact"}
	seenIndexes := make(map[int]struct{})
	for rejectedIndex, row := range rejectedRows {
		canonical, err := canonicalJSON(row)
		if err != nil {
			return rejectedRowAttribution{}, fmt.Errorf("canonicalize rejected row %d: %w", rejectedIndex, err)
		}
		hash := sha256.Sum256([]byte(canonical))
		result.rowHashes = append(result.rowHashes, fmt.Sprintf("%x", hash[:]))
		indexes := indexesByCanonicalRow[canonical]
		mappedByPrimaryKey := false
		if len(indexes) == 0 && hasPrimaryKeyContract {
			if key, ok := transformedRowPrimaryKey(row, primaryKeyContract.arrayIndexes); ok {
				indexes = indexesByPrimaryKey[key]
				mappedByPrimaryKey = len(indexes) > 0
			}
		}
		if len(indexes) == 0 {
			result.mapping = "unmatched"
			continue
		}
		if len(indexes) > 1 {
			if mappedByPrimaryKey {
				result.mapping = "ambiguous_primary_key"
			} else if isExactRejectionMapping(result.mapping) {
				result.mapping = "ambiguous_identical_rows"
			}
		} else if mappedByPrimaryKey && result.mapping == "exact" {
			result.mapping = "exact_primary_key"
		}
		for _, index := range indexes {
			if _, exists := seenIndexes[index]; exists {
				continue
			}
			seenIndexes[index] = struct{}{}
			result.rowIndexes = append(result.rowIndexes, index)
			for _, eventID := range rowEventIDs[index] {
				result.eventIDs = appendUniqueEventID(result.eventIDs, eventID)
			}
		}
	}
	slices.Sort(result.rowIndexes)
	return result, nil
}

type rejectedRowPrimaryKeyContract struct {
	columnNames  []string
	arrayIndexes []int
}

var rejectedRowPrimaryKeyContracts = map[string]rejectedRowPrimaryKeyContract{
	"action":            {columnNames: []string{"idaction"}, arrayIndexes: []int{0}},
	"visit":             {columnNames: []string{"idvisit", "visit_first_action_time"}, arrayIndexes: []int{0, 1}},
	"link":              {columnNames: []string{"idlink_va", "server_time"}, arrayIndexes: []int{0, 1}},
	"conversion":        {columnNames: []string{"idvisit", "idgoal", "buster"}, arrayIndexes: []int{0, 1, 2}},
	"conversion_unique": {columnNames: []string{"idsite", "idorder"}, arrayIndexes: []int{0, 1}},
	"conversion_item":   {columnNames: []string{"idvisit", "idorder", "idaction_sku"}, arrayIndexes: []int{0, 1, 2}},
}

func fixedRowPrimaryKey(raw json.RawMessage, columns []string) (string, bool, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var row map[string]any
	if err := decoder.Decode(&row); err != nil {
		return "", false, err
	}
	values := make([]any, len(columns))
	for index, column := range columns {
		value, exists := row[column]
		if !exists || value == nil {
			return "", false, nil
		}
		values[index] = value
	}
	encoded, err := json.Marshal(values)
	if err != nil {
		return "", false, err
	}
	return string(encoded), true, nil
}

func transformedRowPrimaryKey(raw json.RawMessage, indexes []int) (string, bool) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var row []any
	if err := decoder.Decode(&row); err != nil {
		return "", false
	}
	values := make([]any, len(indexes))
	for index, rowIndex := range indexes {
		if rowIndex < 0 || rowIndex >= len(row) || row[rowIndex] == nil {
			return "", false
		}
		values[index] = row[rowIndex]
	}
	encoded, err := json.Marshal(values)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

func isExactRejectionMapping(mapping string) bool {
	return mapping == "exact" || mapping == "exact_primary_key"
}

func canonicalJSON(raw []byte) (string, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return "", err
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

func flattenRowEventIDs(rows [][]string) []string {
	var result []string
	for _, eventIDs := range rows {
		for _, eventID := range eventIDs {
			result = appendUniqueEventID(result, eventID)
		}
	}
	return result
}

func streamLoadErrorMetricResult(response *StreamLoadResponse) string {
	if response == nil {
		return "error"
	}
	if response.NumberFilteredRows > 0 {
		return "filtered"
	}
	if response.Status == "Label Already Exists" && response.ExistingJobStatus != "FINISHED" {
		return "label_running"
	}
	return "error"
}

func streamLoadTerminalMetricResult(response *StreamLoadResponse) string {
	if response == nil {
		return "invalid_response"
	}
	switch response.Status {
	case "Success":
		return "success"
	case "Publish Timeout":
		return "publish_timeout"
	case "Label Already Exists":
		if response.ExistingJobStatus == "FINISHED" {
			return "label_finished"
		}
	}
	return "invalid_response"
}

func streamActionRows(rows []actionRow) []map[string]any {
	result := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		result = append(result, map[string]any{
			"idaction":   row.ID,
			"name":       row.Name,
			"hash":       row.Hash,
			"type":       row.Type,
			"url_prefix": row.URLPrefix,
		})
	}
	return result
}

func streamVisitRows(rows []visitRow) []map[string]any {
	result := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		profilable := 0
		if row.VisitorID != "" {
			profilable = 1
		}
		result = append(result, map[string]any{
			"idvisit":                     row.VisitID,
			"idsite":                      row.SiteID,
			"idvisitor":                   VisitorIDOrNil(row.VisitorID),
			"visit_last_action_time":      streamTime(row.LastActionTime),
			"config_id":                   ConfigIDOrNil(row.ConfigID),
			"location_ip":                 IPToStringOrNil(row.LocationIP),
			"profilable":                  profilable,
			"user_id":                     nilIfEmpty(row.UserID),
			"visit_first_action_time":     streamTime(row.FirstActionTime),
			"visit_goal_buyer":            row.GoalBuyer,
			"visit_goal_converted":        row.GoalConverted,
			"visitor_returning":           row.VisitorReturning,
			"visitor_seconds_since_first": row.VisitorSecondsFirst,
			"visitor_seconds_since_order": row.VisitorSecondsOrder,
			"visitor_count_visits":        row.VisitorCountVisits,
			"visit_entry_idaction_name":   row.EntryActionName,
			"visit_entry_idaction_url":    row.EntryActionURL,
			"visit_exit_idaction_name":    row.ExitActionName,
			"visit_exit_idaction_url":     row.ExitActionURL,
			"visit_total_actions":         row.TotalActions,
			"visit_total_interactions":    row.TotalInteractions,
			"visit_total_searches":        row.TotalSearches,
			"referer_keyword":             nilIfEmpty(row.RefererKeyword),
			"referer_name":                nilIfEmpty(row.RefererName),
			"referer_type":                row.RefererType,
			"referer_url":                 nilIfEmpty(row.RefererURL),
			"location_browser_lang":       nilIfEmpty(row.LocationBrowserLang),
			"config_browser_engine":       nilIfEmpty(row.ConfigBrowserEngine),
			"config_browser_name":         nilIfEmpty(row.ConfigBrowserName),
			"config_browser_version":      nilIfEmpty(row.ConfigBrowserVersion),
			"config_client_type":          row.ConfigClientType,
			"config_device_brand":         nilIfEmpty(row.ConfigDeviceBrand),
			"config_device_model":         nilIfEmpty(row.ConfigDeviceModel),
			"config_device_type":          row.ConfigDeviceType,
			"config_os":                   nilIfEmpty(row.ConfigOS),
			"config_os_version":           nilIfEmpty(row.ConfigOSVersion),
			"visit_total_events":          row.TotalEvents,
			"visitor_localtime":           nilIfEmpty(row.VisitorLocaltime),
			"visitor_seconds_since_last":  row.VisitorSecondsLast,
			"config_resolution":           nilIfEmpty(row.Resolution),
			"config_cookie":               row.ConfigCookie,
			"config_flash":                row.ConfigFlash,
			"config_java":                 row.ConfigJava,
			"config_pdf":                  row.ConfigPDF,
			"config_quicktime":            row.ConfigQuickTime,
			"config_realplayer":           row.ConfigRealPlayer,
			"config_silverlight":          row.ConfigSilverlight,
			"config_windowsmedia":         row.ConfigWindowsMedia,
			"visit_total_time":            row.TotalTime,
			"location_city":               nilIfEmpty(row.LocationCity),
			"location_country":            nilIfEmpty(row.LocationCountry),
			"location_latitude":           row.LocationLatitude,
			"location_longitude":          row.LocationLongitude,
			"location_region":             nilIfEmpty(row.LocationRegion),
			"last_idlink_va":              row.LastIDLinkVA,
			"ai_agent_name":               nilIfEmpty(row.AIAgentName),
			"custom_dimension_1":          nilIfEmpty(row.CustomDimension1),
			"custom_dimension_2":          nilIfEmpty(row.CustomDimension2),
			"custom_dimension_3":          nilIfEmpty(row.CustomDimension3),
			"custom_dimension_4":          nilIfEmpty(row.CustomDimension4),
			"custom_dimension_5":          nilIfEmpty(row.CustomDimension5),
		})
	}
	return result
}

func streamLinkRows(rows []linkRow) []map[string]any {
	result := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		urlRef := int64(0)
		if row.ActionURLRef != nil {
			urlRef = *row.ActionURLRef
		}
		result = append(result, map[string]any{
			"idlink_va":                    row.LinkID,
			"idsite":                       row.SiteID,
			"idvisitor":                    VisitorIDOrNil(row.VisitorID),
			"idvisit":                      row.VisitID,
			"idaction_url_ref":             urlRef,
			"idaction_name_ref":            row.ActionNameRef,
			"custom_float":                 row.CustomFloat,
			"pageview_position":            row.PageviewPos,
			"server_time":                  streamTime(row.ServerTime),
			"idpageview":                   nilIfEmpty(row.PageviewID),
			"idaction_name":                row.ActionName,
			"idaction_url":                 row.ActionURL,
			"search_cat":                   row.SearchCat,
			"search_count":                 row.SearchCount,
			"time_spent_ref_action":        row.TimeSpentRefAction,
			"idaction_product_cat":         row.ProductCat,
			"idaction_product_cat2":        row.ProductCat2,
			"idaction_product_cat3":        row.ProductCat3,
			"idaction_product_cat4":        row.ProductCat4,
			"idaction_product_cat5":        row.ProductCat5,
			"idaction_product_name":        row.ProductName,
			"product_price":                row.ProductPrice,
			"idaction_product_sku":         row.ProductSKU,
			"idaction_event_action":        row.EventAct,
			"idaction_event_category":      row.EventCat,
			"idaction_content_interaction": row.ContentInteraction,
			"idaction_content_name":        row.ContentName,
			"idaction_content_piece":       row.ContentPiece,
			"idaction_content_target":      row.ContentTarget,
			"time_dom_completion":          row.TimeDOMCompletion,
			"time_dom_processing":          row.TimeDOMProcessing,
			"time_network":                 row.TimeNetwork,
			"time_on_load":                 row.TimeOnLoad,
			"time_server":                  row.TimeServer,
			"time_transfer":                row.TimeTransfer,
			"time_spent":                   nil,
			"custom_dimension_1":           nilIfEmpty(row.CustomDimension1),
			"custom_dimension_2":           nilIfEmpty(row.CustomDimension2),
			"custom_dimension_3":           nilIfEmpty(row.CustomDimension3),
			"custom_dimension_4":           nilIfEmpty(row.CustomDimension4),
			"custom_dimension_5":           nilIfEmpty(row.CustomDimension5),
		})
	}
	return result
}

func streamConversionRows(rows []ConversionRow) []map[string]any {
	result := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		result = append(result, streamConversionRow(row, true))
	}
	return result
}

func streamConversionUniqueRows(rows []ConversionRow) []map[string]any {
	result := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		if row.Mutation == mutationDelete || row.IDOrder == "" {
			continue
		}
		result = append(result, streamConversionRow(row, false))
	}
	return result
}

func streamConversionRow(row ConversionRow, includeMutation bool) map[string]any {
	result := map[string]any{
		"idvisit":                     row.IDVisit,
		"idgoal":                      row.IDGoal,
		"buster":                      row.Buster,
		"idsite":                      row.IDSite,
		"idvisitor":                   VisitorIDOrNil(row.IDVisitor),
		"server_time":                 streamTime(row.ServerTime),
		"idaction_url":                row.IDActionURL,
		"idlink_va":                   row.IDLinkVA,
		"idorder":                     row.IDOrder,
		"items":                       row.Items,
		"url":                         row.URL,
		"revenue":                     row.Revenue,
		"revenue_shipping":            row.RevenueShipping,
		"revenue_subtotal":            row.RevenueSubtotal,
		"revenue_tax":                 row.RevenueTax,
		"revenue_discount":            row.RevenueDiscount,
		"pageviews_before":            row.PageviewsBefore,
		"visitor_returning":           row.VisitorReturning,
		"visitor_seconds_since_first": row.VisitorSecondsFirst,
		"visitor_seconds_since_order": row.VisitorSecondsOrder,
		"visitor_count_visits":        row.VisitorCountVisits,
		"referer_keyword":             nilIfEmpty(row.RefererKeyword),
		"referer_name":                nilIfEmpty(row.RefererName),
		"referer_type":                row.RefererType,
		"config_browser_name":         nilIfEmpty(row.ConfigBrowserName),
		"config_client_type":          row.ConfigClientType,
		"config_device_brand":         nilIfEmpty(row.ConfigDeviceBrand),
		"config_device_model":         nilIfEmpty(row.ConfigDeviceModel),
		"config_device_type":          row.ConfigDeviceType,
		"location_city":               nilIfEmpty(row.LocationCity),
		"location_country":            nilIfEmpty(row.LocationCountry),
		"location_latitude":           row.LocationLatitude,
		"location_longitude":          row.LocationLongitude,
		"location_region":             nilIfEmpty(row.LocationRegion),
		"custom_dimension_1":          nilIfEmpty(row.CustomDimension1),
		"custom_dimension_2":          nilIfEmpty(row.CustomDimension2),
		"custom_dimension_3":          nilIfEmpty(row.CustomDimension3),
		"custom_dimension_4":          nilIfEmpty(row.CustomDimension4),
		"custom_dimension_5":          nilIfEmpty(row.CustomDimension5),
	}
	if includeMutation {
		result["__op"] = row.Mutation
	}
	return result
}

func streamConversionItemRows(rows []ConversionItemRow) []map[string]any {
	result := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		result = append(result, map[string]any{
			"__op":               row.Mutation,
			"idsite":             row.IDSite,
			"idvisitor":          VisitorIDOrNil(row.IDVisitor),
			"server_time":        streamTime(row.ServerTime),
			"idvisit":            row.IDVisit,
			"idorder":            row.IDOrder,
			"idaction_sku":       row.IDActionSKU,
			"idaction_name":      int64PtrToInt(row.IDActionName),
			"idaction_category":  int64PtrToInt(row.IDActionCategory),
			"idaction_category2": int64PtrToInt(row.IDActionCategory2),
			"idaction_category3": int64PtrToInt(row.IDActionCategory3),
			"idaction_category4": int64PtrToInt(row.IDActionCategory4),
			"idaction_category5": int64PtrToInt(row.IDActionCategory5),
			"price":              row.Price,
			"quantity":           row.Quantity,
			"deleted":            row.Deleted,
		})
	}
	return result
}

func streamTime(value time.Time) any {
	if value.IsZero() {
		return nil
	}
	return value.Format("2006-01-02 15:04:05.000000")
}
