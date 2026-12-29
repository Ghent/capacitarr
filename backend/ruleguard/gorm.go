//go:build ruleguard

// Package gorules holds this project's custom lint rules. The gocritic linter
// runs them (see .golangci.yml). They are not part of the build.
package gorules

import "github.com/quasilyte/go-ruleguard/dsl"

// uncheckedGormError reports GORM calls whose result is dropped, also when it is
// assigned to _. errcheck does not see them, because GORM returns *gorm.DB and
// not an error. It is fine to drop the result of Rollback: the error that caused
// it is already reported.
func uncheckedGormError(m dsl.Matcher) {
	m.Import("gorm.io/gorm")

	m.Match(`$db.$method($*_)`).
		Where(m["$$"].Type.Is(`*gorm.DB`) &&
			m["$$"].Node.Parent().Is(`ExprStmt`) &&
			!m["method"].Text.Matches(`^Rollback$`)).
		Report(`the database error of $method is ignored: check .Error`)

	m.Match(`_ = $db.$method($*_)`).
		Where(m["db"].Type.Is(`*gorm.DB`) &&
			!m["method"].Text.Matches(`^(Rollback|AddError)$`)).
		Report(`the database error of $method is ignored: check .Error`)
}
