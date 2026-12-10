package publish

// NotionDBTitle 과 NotionDBSchema 는 지원자 목록 데이터베이스의 이름과 열이다. (cmd/notion-setup 이 만든다)
// 열 이름은 발행기가 행을 쓸 때 그대로 쓰므로, 바꾸면 이미 만든 데이터베이스와 어긋난다.
const (
	NotionDBTitle  = "지원자 심사"
	NotionDBSchema = `CREATE TABLE ("이름" TITLE, "직무" RICH_TEXT, "판정" SELECT('합격':green, '불합격':red, '조건부합격':purple), "경력" NUMBER, "합의" CHECKBOX, "연봉 검증" RICH_TEXT, "접수 ID" RICH_TEXT)`
)
