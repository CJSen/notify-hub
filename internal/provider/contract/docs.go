package contract

import (
	"io/fs"
)

// DocsFileName 是插件自带接入文档的固定文件名，位于 <插件>/webui/ 下。
//
// 用约定文件名而不是新增接口方法：文档是可选的，为一个可选能力让 8 个插件
// 各实现一个空方法只会制造样板。需要文档的插件放一个同名 HTML 即可，
// 由 webui.DocsHandler 通过注入的 resolver 读到。
const DocsFileName = "docs.html"

// PluginDocs 返回插件自带的接入文档内容。
//
// webui 包不依赖 provider 包（它只吐静态文件），所以文档的取用由挂载方注入；
// 这里提供唯一一份「怎么从插件拿文档」的实现，避免 admin 列表与 DocsHandler 各写一套。
func PluginDocs(p Provider) ([]byte, bool) {
	ap, ok := p.(AdminProvider)
	if !ok {
		return nil, false
	}
	fsys := ap.WebUI()
	if fsys == nil {
		return nil, false
	}
	data, err := fs.ReadFile(fsys, DocsFileName)
	if err != nil || len(data) == 0 {
		return nil, false
	}
	return data, true
}

// HasPluginDocs 用于列表接口标注某个平台是否带文档，前端据此决定要不要给入口。
func HasPluginDocs(p Provider) bool {
	_, ok := PluginDocs(p)
	return ok
}
