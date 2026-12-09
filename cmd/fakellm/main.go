package main

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
)

func main() {
	replies := map[string]string{
		"당신은 채용 서류 검증 담당자": `{"name":"김하늘","years_of_exp":5,"desired_salary_man_won":6500,"education":"학사","job_changes":2,"skills":["Go"]}`,
		"당신은 실무 기술 리드":     `{"score":4,"comment":"좋음","concerns":[]}`,
		"당신은 HR 담당관":       `{"score":4,"comment":"좋음","concerns":[]}`,
		"당신은 심사 합의 담당자":    `{"is_consensus":true,"final_decision":"합격","conflict_reasons":[],"interview_questions":["q1","q2","q3"]}`,
	}
	http.HandleFunc("/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var req struct{ Messages []struct{ Content string } }
		json.Unmarshal(b, &req)
		for k, v := range replies {
			if strings.HasPrefix(req.Messages[0].Content, k) {
				json.NewEncoder(w).Encode(map[string]any{"model": "fake", "choices": []any{map[string]any{"message": map[string]string{"role": "assistant", "content": v}}}})
				return
			}
		}
		w.WriteHeader(500)
	})
	http.ListenAndServe("127.0.0.1:18090", nil)
}
