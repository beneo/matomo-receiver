#!/bin/bash
# Integration test script for matomo-receiver
# Compares Go implementation results with PHP Matomo reference data

set -e

ENDPOINT="${MATOMO_ENDPOINT:-http://localhost:8080}"
STARROCKS_HOST="${STARROCKS_HOST:-127.0.0.1}"
STARROCKS_PORT="${STARROCKS_PORT:-9030}"

echo "=== Matomo Receiver Integration Test ==="
echo "Endpoint: $ENDPOINT"
echo ""

# Colors
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
NC='\033[0m' # No Color

# Step 1: Clear data
echo "Step 1: Clearing Redis and StarRocks data..."
redis-cli FLUSHALL > /dev/null 2>&1 || { echo "Warning: Redis flush failed"; }

docker exec -i starrocks mysql -P 9030 -h 127.0.0.1 -u root <<'EOF' 2>/dev/null
USE matomo;
TRUNCATE TABLE matomo_log_visit;
TRUNCATE TABLE matomo_log_action;
TRUNCATE TABLE matomo_log_link_visit_action;
TRUNCATE TABLE matomo_log_conversion;
TRUNCATE TABLE matomo_log_conversion_unique;
TRUNCATE TABLE matomo_log_conversion_item;
EOF
echo -e "${GREEN}Data cleared${NC}"
echo ""

# Step 2: Send test requests
echo "Step 2: Sending 3 test requests..."
echo ""

# Request 1: Empty action_name, no uid
echo "  Request 1: Empty action_name, no uid"
curl -s -w "  HTTP Status: %{http_code}\n" \
  "${ENDPOINT}/matomo.php?action_name=&idsite=1&rec=1&r=897937&h=4&m=2&s=32&url=http%3A%2F%2Fsmart-campus.yunzhiyuan100.com.cn%2F&_id=d494dfc5e68d42c7&_idn=0&_refts=0&send_image=0&pdf=1&qt=0&realp=0&wma=0&fla=0&java=0&ag=0&cookie=1&res=1728x1117&pv_id=D6z2n6&pf_net=0&pf_srv=21&pf_tfr=0" \
  -X 'POST' \
  -H 'content-type: application/x-www-form-urlencoded; charset=utf-8' \
  -H 'user-agent: Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Safari/537.36' \
  -o /dev/null

# Request 2: action_name=首页, with uid
echo "  Request 2: action_name=首页, with uid"
curl -s -w "  HTTP Status: %{http_code}\n" \
  "${ENDPOINT}/matomo.php?action_name=%E9%A6%96%E9%A1%B5&idsite=1&rec=1&r=061342&h=4&m=2&s=33&url=http%3A%2F%2Fsmart-campus.yunzhiyuan100.com.cn%2F&uid=vvQTT%23vMWTT%23vvFNbMQTT%236%23(%E5%86%85%E6%B5%8B%EF%BC%89%E6%96%B0%E6%B0%91%E5%B0%8F%E5%AD%A6%23%EF%BC%88%E5%86%85%E6%B5%8B%EF%BC%89%E6%96%B0%E6%B0%91%E5%B0%8F%E5%AD%A6%23%E7%A5%9D&_id=d494dfc5e68d42c7&_idn=0&_refts=0&send_image=0&pdf=1&qt=0&realp=0&wma=0&fla=0&java=0&ag=0&cookie=1&res=1728x1117&pv_id=85IqH8&pf_net=0&pf_srv=21&pf_tfr=0&pf_dm1=382" \
  -X 'POST' \
  -H 'content-type: application/x-www-form-urlencoded; charset=utf-8' \
  -H 'user-agent: Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Safari/537.36' \
  -o /dev/null

# Request 3: action_name=编辑预约表单, different URL, with uid
echo "  Request 3: action_name=编辑预约表单, with uid"
curl -s -w "  HTTP Status: %{http_code}\n" \
  "${ENDPOINT}/matomo.php?action_name=%E7%BC%96%E8%BE%91%E9%A2%84%E7%BA%A6%E8%A1%A8%E5%8D%95&idsite=1&rec=1&r=147239&h=4&m=3&s=5&url=http%3A%2F%2Fsmart-campus.yunzhiyuan100.com.cn%2Faio%2Fpsychic%2Fcreate&uid=vvQTT%23vMWTT%23vvFNbMQTT%236%23(%E5%86%85%E6%B5%8B%EF%BC%89%E6%96%B0%E6%B0%91%E5%B0%8F%E5%AD%A6%23%EF%BC%88%E5%86%85%E6%B5%8B%EF%BC%89%E6%96%B0%E6%B0%91%E5%B0%8F%E5%AD%A6%23%E7%A5%9D&_id=d494dfc5e68d42c7&_idn=0&_refts=0&send_image=0&pdf=1&qt=0&realp=0&wma=0&fla=0&java=0&ag=0&cookie=1&res=1728x1117&pf_net=0&pf_srv=21&pf_tfr=0&pf_dm1=382&pf_dm2=1079&pf_onl=15&pv_id=fK5OBi" \
  -X 'POST' \
  -H 'content-type: application/x-www-form-urlencoded; charset=utf-8' \
  -H 'user-agent: Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Safari/537.36' \
  -o /dev/null

echo ""
echo "Waiting 5 seconds for batch flush..."
sleep 5

# Step 3: Query and display results
echo ""
echo "Step 3: Querying database results..."
echo ""

docker exec -i starrocks mysql -P 9030 -h 127.0.0.1 -u root <<'EOF'
USE matomo;

SELECT '========== matomo_log_visit ==========' AS '';
SELECT
    idvisit,
    idsite,
    HEX(idvisitor) as idvisitor,
    user_id,
    visit_first_action_time,
    visit_last_action_time,
    visitor_returning,
    visitor_count_visits,
    visit_total_actions,
    visit_entry_idaction_url,
    visit_entry_idaction_name,
    visit_exit_idaction_url,
    visit_exit_idaction_name,
    config_browser_name,
    config_os,
    config_device_type,
    config_resolution,
    visit_total_time
FROM matomo_log_visit\G

SELECT '========== matomo_log_action ==========' AS '';
SELECT
    idaction,
    type,
    CASE type
        WHEN 1 THEN 'URL'
        WHEN 2 THEN 'Outlink'
        WHEN 3 THEN 'Download'
        WHEN 4 THEN 'PageTitle'
        WHEN 10 THEN 'EventCat'
        WHEN 11 THEN 'EventAct'
        ELSE CAST(type AS CHAR)
    END as type_name,
    name,
    hash,
    url_prefix,
    CASE url_prefix
        WHEN 0 THEN 'http://'
        WHEN 1 THEN 'http://www.'
        WHEN 2 THEN 'https://'
        WHEN 3 THEN 'https://www.'
        ELSE 'NULL'
    END as prefix_desc
FROM matomo_log_action
ORDER BY idaction;

SELECT '========== matomo_log_link_visit_action ==========' AS '';
SELECT
    idlink_va,
    idvisit,
    pageview_position,
    server_time,
    idpageview,
    idaction_url,
    idaction_name,
    idaction_url_ref,
    idaction_name_ref,
    time_spent_ref_action,
    time_network,
    time_server,
    time_transfer
FROM matomo_log_link_visit_action
ORDER BY server_time;

SELECT '========== Row Counts ==========' AS '';
SELECT 'matomo_log_visit' as table_name, COUNT(*) as count FROM matomo_log_visit
UNION ALL SELECT 'matomo_log_action', COUNT(*) FROM matomo_log_action
UNION ALL SELECT 'matomo_log_link_visit_action', COUNT(*) FROM matomo_log_link_visit_action;

SELECT '========== URL Normalization Verification ==========' AS '';
-- Check that URLs are stored without protocol prefix
SELECT
    CASE
        WHEN COUNT(*) = 0 THEN 'PASS: No URLs with http:// or https:// prefix'
        ELSE CONCAT('FAIL: ', COUNT(*), ' URLs still have protocol prefix')
    END as url_normalization_check
FROM matomo_log_action
WHERE type IN (1, 2, 3)  -- URL, Outlink, Download
  AND (name LIKE 'http://%' OR name LIKE 'https://%');

-- Verify url_prefix is set for URL types
SELECT
    CASE
        WHEN COUNT(*) = 0 THEN 'PASS: All URL-type actions have url_prefix set'
        ELSE CONCAT('FAIL: ', COUNT(*), ' URL-type actions missing url_prefix')
    END as url_prefix_check
FROM matomo_log_action
WHERE type IN (1, 2, 3)  -- URL, Outlink, Download
  AND url_prefix IS NULL;

-- Verify known hash values match PHP Matomo
SELECT
    CASE
        WHEN hash = 1551074814 THEN 'PASS: Hash matches PHP Matomo (1551074814)'
        ELSE CONCAT('FAIL: Hash mismatch, got ', hash, ' expected 1551074814')
    END as hash_check
FROM matomo_log_action
WHERE name = 'smart-campus.yunzhiyuan100.com.cn/'
LIMIT 1;
EOF

echo ""
echo "=== Test Complete ==="
