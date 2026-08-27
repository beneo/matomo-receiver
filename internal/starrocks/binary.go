package starrocks

import (
	"encoding/hex"
	"net"
	"strings"
)

// idvisitor / config_id 在本项目的 StarRocks schema 里是 VARCHAR(16)，存 16 位大写 hex 字符串，
// location_ip 是 VARCHAR(39)，存点分/冒号文本 —— 与 PHP Matomo 的 BINARY(8) / VARBINARY(16) 不同。
//
// 迁移到 VARCHAR 之前这里还有一组 HexToBinary / IPToBinary / HexBytes 辅助函数，已随迁移删除：
// 对 VARCHAR 列用 UNHEX() 或绑定 []byte，会把 16 字符 hex 写成 8 个原始字节，
// 造成乱码且无法与其他表按 idvisitor JOIN。写入路径统一走下面这几个函数。

// VisitorIDToHex 规范化 16 位 hex 字符串（大写）。输入非法时返回空字符串。
func VisitorIDToHex(hexStr string) string {
	if len(hexStr) != 16 {
		return ""
	}
	if _, err := hex.DecodeString(hexStr); err != nil {
		return ""
	}
	return strings.ToUpper(hexStr)
}

// ConfigIDToHex 规范化 config_id。与 visitor_id 同为 VARCHAR(16) hex，校验规则一致。
func ConfigIDToHex(hexStr string) string {
	return VisitorIDToHex(hexStr)
}

// IPToString 规范化 IP 文本（IPv4/IPv6）。输入非法时返回空字符串。
func IPToString(ipStr string) string {
	ip := net.ParseIP(ipStr)
	if ip == nil {
		return ""
	}
	return ip.String()
}

// VisitorIDOrNil 返回可直接作为 SQL 参数的 visitor_id：非法输入绑定为 NULL 而非空串，
// 避免把空串写进列里 —— 空串既过不了 hex 校验，也 JOIN 不上其他表。
func VisitorIDOrNil(hexStr string) any {
	return emptyToNil(VisitorIDToHex(hexStr))
}

// ConfigIDOrNil 返回可直接作为 SQL 参数的 config_id。
func ConfigIDOrNil(hexStr string) any {
	return emptyToNil(ConfigIDToHex(hexStr))
}

// IPToStringOrNil 返回可直接作为 SQL 参数的 location_ip。
func IPToStringOrNil(ipStr string) any {
	return emptyToNil(IPToString(ipStr))
}

func emptyToNil(s string) any {
	if s == "" {
		return nil
	}
	return s
}
