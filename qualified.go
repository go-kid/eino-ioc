package einoioc

import "github.com/cloudwego/eino/components/model"

// QualifiedModel gives an Eino agentic model an ioc qualifier and component
// name. It satisfies ioc's WireQualifier and NamingComponent interfaces, so
// several models of the same Go type can coexist:
//
//	Fast model.AgenticModel "wire:\",qualifier=fast\""
//	Deep model.AgenticModel "wire:\",qualifier=deep\""
//	All  []model.AgenticModel "wire:\"\""
type QualifiedModel struct {
	model.AgenticModel
	QualifierName string
	ComponentName string
}

// NewQualifiedModel wraps m and uses qualifier for both ioc's qualifier and,
// unless changed, the component name. ioc rejects two components with the same
// name, so a distinct name/qualifier is required for every variant.
func NewQualifiedModel(m model.AgenticModel, qualifier string) *QualifiedModel {
	return &QualifiedModel{AgenticModel: m, QualifierName: qualifier}
}

// Qualifier implements ioc's WireQualifier interface.
func (m *QualifiedModel) Qualifier() string { return m.QualifierName }

// Naming implements ioc's NamingComponent interface.
func (m *QualifiedModel) Naming() string {
	if m.ComponentName != "" {
		return m.ComponentName
	}
	return m.QualifierName
}

// Unwrap returns the wrapped agentic model.
func (m *QualifiedModel) Unwrap() model.AgenticModel { return m.AgenticModel }

var (
	_ model.AgenticModel              = (*QualifiedModel)(nil)
	_ interface{ Qualifier() string } = (*QualifiedModel)(nil)
	_ interface{ Naming() string }    = (*QualifiedModel)(nil)
)
