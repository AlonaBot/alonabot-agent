package messaging

import "regexp"

// attachmentReference 匹配 src 属性、CSS url() 与 Markdown 图片地址中的附件引用；其余写法由受限后端拒绝。
var attachmentReference = regexp.MustCompile(`(?i)(\bsrc\s*=\s*["']?|\burl\(\s*(?:["']|&quot;|&#39;)?|\]\(\s*<?)attachment:([^\s"'<>()&]*)`)

// rewriteAttachments 把附件引用替换为 resolve 返回的地址，任一引用失败时返回首个错误。
func rewriteAttachments(source string, resolve func(string) (string, error)) (string, error) {
	var failure error
	out := attachmentReference.ReplaceAllStringFunc(source, func(match string) string {
		groups := attachmentReference.FindStringSubmatch(match)
		uri, err := resolve(groups[2])
		if err != nil && failure == nil {
			failure = err
		}
		return groups[1] + uri
	})
	return out, failure
}
