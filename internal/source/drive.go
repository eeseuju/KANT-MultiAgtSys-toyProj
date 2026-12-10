package source

// DriveFile 은 Google Drive 파일 목록의 한 건이다. (Drive 어댑터가 채우고 화면이 보여 준다)
type DriveFile struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	MimeType string `json:"mimeType"`
	Modified string `json:"modifiedTime"`
}
