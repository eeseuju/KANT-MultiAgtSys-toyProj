# 채용 서류 심사 멀티 에이전트

이력서를 올리면 서류를 검증하는 팀과 심사위원들이 동시에 일하고 → 의견이 갈리면 합의로 조율하고 → 결과를 Notion에 남기는 흐름을 직접 만들어 보는 학습용 미니 프로젝트

```
📄 이력서 → 접수·중복 확인 → [ 서류 검증 팀 ∥ 심사위원 토론 팀 ] → 합의 (갈리면 재심의) → 📝 Notion 발행
```

<br>

## 프로젝트 목적

- 그래프 엔진 직접 만들기: 상태, 노드, 조건부 분기, 체크포인트와 이어서 실행, 리듀서
- 서브그래프(계층형 팀)와 동시 실행(병렬 팀, 에이전트 간 토론), 충돌을 합의로 조율하는 재심의 루프
- Streamable HTTP MCP 서버와 클라이언트(연봉 밴드, Notion, Google Drive), Langfuse 추적과 프롬프트 관리
- 같은 설계를 다른 언어([이전 프로젝트](https://github.com/eeseuju/KANT-SeqLoopWkfl-toyProj)는 Rust)로 만들어 비교하기

**목적 외**

- 결과가 현실에서 맞는지는 목표가 아니다. 정확도나 공정성은 검증하지 않고 판단기준은 공고문에 의존한다.
- 언어는 에이전트 개발에 Go가 유리해서 고른 것이 아니라 새로운 언어를 경험해 보려는 선택이다.

<br>

## 프로젝트 구조

```
KANT-MultiAgtSys-toyProj/
├─ go.mod
├─ .env.example                   # 필요한 환경 변수와 설명
├─ .gitignore
├─ prompts/                       # 모델에 보내는 프롬프트(.txt): 사실 추출, 기술, HR, 합의 (prompts.go 가 실행 파일에 넣는다)
├─ deploy/
│  ├─ hr-pg.yaml                  # 심사용 Postgres (Podman 용 Kubernetes YAML)
│  ├─ hr-pg.env.example.yaml      # Postgres 사용자·비밀번호 견본 (실제 값 파일은 git 제외)
│  └─ langfuse/                   # Langfuse 셀프호스팅 YAML과 비밀 값 생성 스크립트
├─ scripts/dev-up.sh              # Postgres, Langfuse, 연봉 MCP, 서버를 한 번에 켜기
├─ docs/                          # 학습 노트 (준비 중)
├─ cmd/
│  ├─ server/                     # 서버 (API + 담당자 화면)
│  ├─ salary-mcp/                 # 연봉 밴드 MCP 서버
│  ├─ notion-login/, notion-setup/   # Notion 로그인, 결과 DB 만들기
│  ├─ drive-login/                # Google Drive 로그인
│  ├─ prompt-seed/, prompt-get/   # 프롬프트를 Langfuse에 올리기 / 읽기
│  └─ echo-mcp/, echo-client/, salary-client/, trace-demo/   # 단계별 학습용 데모
├─ internal/
│  ├─ engine/                     # 범용 그래프 엔진 (심사 내용을 모름)
│  │  ├─ graph.go                 #   Graph, Compiled: Invoke, Resume
│  │  ├─ parallel.go, subgraph.go #   병렬 구간, 서브그래프
│  │  ├─ checkpoint.go, postgres.go   # 체크포인트 저장소 (메모리 / Postgres)
│  │  └─ reducer.go, observe.go   #   상태 합치기, 관찰자 훅
│  ├─ screening/                  # 이 프로젝트만의 그래프
│  │  ├─ state.go                 #   CandidateScreeningState
│  │  ├─ graph.go, nodes.go       #   노드 연결, 감독, 발행
│  │  ├─ verify_team.go           #   서류 검증 서브그래프 (읽기, 사실 추출, 연봉 확인)
│  │  └─ debate.go, consensus.go  #   토론, 합의와 재심의
│  ├─ domain/                     # 접수(Submission), 공고(Job), 저장소 약속(Store). 다른 패키지를 가져오지 않는다
│  ├─ api/                        # HTTP API
│  │  ├─ api.go, limit.go         #   접수·조회, 중복 방어, IP당 요청 제한
│  │  ├─ store.go                 #   domain.Store 구현 (메모리 / Postgres)
│  │  ├─ jobs.go, staff.go        #   채용 공고, 담당자 인증과 링크
│  │  └─ drive.go                 #   Google Drive 목록, 이력서 가져오기
│  ├─ web/                        # 담당자 화면을 내려 주는 코드
│  │  └─ static/                  #   HTML, CSS, JS, 폰트, 픽셀 스프라이트(office/)
│  ├─ llm/                        # OpenAI 호환 chat/completions 호출 (http.go, 이미지 첨부 포함), 시험용 가짜 모델(mock.go)
│  ├─ mcpclient/                  # 연봉(salary.go), Notion(notion.go), Drive(drive.go) MCP 클라이언트
│  ├─ salarymcp/, echomcp/        # MCP 서버 구현
│  ├─ publish/                    # 결과 발행 (publish.go: 파일, notion.go: Notion 행)
│  ├─ source/                     # 이력서 읽기
│  │  ├─ source.go                #   txt, PDF 글자 추출
│  │  ├─ ocr.go                   #   글자가 없는 이미지 PDF 를 LLM 으로 읽기 (OCR)
│  │  └─ drive.go                 #   Drive 파일 목록의 항목 형식
│  ├─ langfuse/                   # Langfuse 클라이언트 (client.go), 추적 전송 (otlp.go), 프롬프트 가져오기 (remote.go)
│  ├─ trace/                      # 엔진 관찰자로 심사 과정을 추적으로 남기기
│  └─ envfile/, googleauth/, notionauth/   # .env 읽기, OAuth 로그인
├─ testdata/resumes/              # 시험용 가짜 이력서 (sample.txt, sample.pdf)
└─ uploads/, out/, .tokens/       # 올라온 이력서, 결과 파일, 로그인 토큰 (자동 생성, git 제외)
```

**[참고] 계층 구조**

| 계층      | 위치                                                                                           | 내용                                                                                                       |
| --------- | ---------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------- |
| 진입점    | `cmd/`, `internal/web/`                                                                        | 실행 파일, 담당자 화면                                                                                     |
| 응용      | `internal/api/`                                                                                | 접수, 중복 방어, 요청 제한, 공고, 담당자 인증                                                              |
| 도메인    | `internal/domain/`, `internal/screening/`                                                      | 접수·공고와 저장소 약속, 심사 상태·결정·합의 규칙                                                          |
| 범용 기반 | `internal/engine/`                                                                             | 심사 내용을 모르는 그래프 엔진                                                                             |
| 어댑터    | `llm/`, `mcpclient/`, `publish/`, `source/`, `langfuse/`, `engine/postgres.go`, `api/store.go` | 모델, MCP, 파일, DB 같은 바깥 연동. 안쪽이 정한 인터페이스(`screening.Deps`, `domain.Store` 등)를 구현한다 |

- 의존은 안쪽으로만 향한다. `cmd → api → screening → engine`, 어댑터는 인터페이스를 구현해서 `cmd`에서 끼워 넣는다.
- 완전히 분리하지는 못했다. `publish.Dossier`에는 Notion 데이터베이스 열이 섞여 있고, 심사 상태에 화면 옵션(`skip_salary`)이 들어 있다.

<br>

## 프로젝트 개발환경

| 구분       | 스택                                                                                                    |
| ---------- | ------------------------------------------------------------------------------------------------------- |
| 언어       | Go (병렬 구간과 토론 팀을 고루틴과 채널로 구현)                                                         |
| 라이브러리 | `go-sdk`(MCP) / `pgx`(Postgres) / `ledongthuc/pdf`(PDF 글자 추출) / `golang.org/x/oauth2`(Drive 로그인) |
| 인프라     | Postgres 17 (체크포인트, 접수 기록, 공고) / Langfuse (추적, 프롬프트 관리) / Podman + Kubernetes YAML   |
| 연동       | 연봉 밴드 MCP (직접 만든 서버) / Notion MCP (결과 DB) / Google Drive MCP (이력서 가져오기)              |
| 모델       | 이미지 PDF를 지원하는 OpenAI 호환 `chat/completions` 형식이면 무엇이든                                  |

_※ 화면은 별도 프레임워크 없이 서버가 정적 파일(HTML, CSS, JS)로 내려 준다. 프론트 빌드 단계가 없다._
_※ Podman을 사용한 특별한 이유는 없다. 이전 프로젝트는 kiri를 사용했기 때문에 또 다른 환경을 경험해보려했다._

<br>

## 프로젝트 에피소드

- Go에서 LangGraph에 대응하는 라이브러리를 쓰지 않고, 원리도 배울 겸 작은 그래프 엔진을 직접 만들었다.
- 엔진은 `CandidateScreeningState`를 전혀 모른다. 제네릭 상태 타입만 알기 때문에 심사가 아닌 다른 그래프도 올릴 수 있다.
- 스트리밍과 Pregel 방식 스케줄링은 구현하지 않았다. 병렬 구간은 분기마다 체크포인트를 남기는 것까지만 만들었다.

| LangGraph                            | 이 프로젝트                                   |
| ------------------------------------ | --------------------------------------------- |
| `StateGraph`, `add_node`, `add_edge` | `Graph`, `AddNode`, `AddEdge`                 |
| Conditional Edge                     | `AddConditionalEdges`                         |
| subgraph                             | `AddSubgraph` (안쪽 체크포인트는 남기지 않음) |
| 병렬 노드                            | `AddParallel` (고루틴, 분기별 체크포인트)     |
| reducer                              | `SetMerge`, `Append`, `MergeMaps` 등          |
| `AsyncPostgresSaver`                 | `PostgresSaver` (`pgx`)                       |
| 이어서 실행                          | `Resume`                                      |

**[참고] 그래프 흐름**

```
main_supervisor → teams[ verify_team ∥ debate_team ] → consensus ─ 합의 or 한도 ─→ publish_notion → END
      ↑                                                        │
      └── (재심의) main_supervisor → debate_retry → consensus ←┘
```

- `main_supervisor` : 입력(이력서 경로, 직무)을 확인하고 처음이면 두 팀으로, 재심의면 토론 팀만 다시 보낸다.
- `verify_team` (서브그래프) : 이력서를 읽고(`read_resume`) → 사실을 뽑고(`extract_facts`: 이름, 연차, 희망 연봉) → 연봉 MCP 서버로 밴드와 비교한다(`check_salary`).
  - 연봉 검사기가 꺼져 있거나 연결이 안 되면 심사는 멈추지 않고 결과에 "검사기 비활성화"라고 남는다.
- `debate_team` : 실무 리드와 인사 담당이 고루틴 둘로 돌며 채널로 메시지를 주고받는다. 점수와 의견을 낸다.
  - 서류 검증 팀과 토론 팀은 서로 기다리지 않고 동시에 돈다. 한 분기가 끝나면 그 결과를 바로 체크포인트로 저장하므로, 서버가 죽었다 켜져도 끝난 분기는 다시 돌리지 않는다.
- `consensus` : 두 평가를 보고 합의 여부와 최종 판정(합격 / 불합격 / 조건부합격), 면접 질문을 낸다. 의견이 갈리면 재심의로 돌아가고 최대 2번까지만 돈다. 한도에 닿으면 마지막 판단으로 단일 판정을 낸다.
- `publish_notion` : 결과를 Notion 데이터베이스의 한 행으로 넣는다. Notion 설정이 없으면 `out/` 폴더에 문서 파일로 남긴다.

**[참고] 이력서 읽기 (OCR)**

- 읽는 순서 : `.txt`는 그대로 읽고, `.pdf`는 먼저 들어 있는 글자를 뽑는다. 글자가 없는 PDF(스캔, 캡처)일 때만 아래 OCR로 넘어간다.
- 별도의 OCR 프로그램(Tesseract 등)을 설치하지 않는다. PDF 안의 JPEG 이미지를 꺼내 이미지를 지원하는 LLM에게 "보이는 글자를 그대로 옮겨 적어라"고 시킨다. (`internal/source/ocr.go`)
- 읽은 결과는 이력서 옆에 `<파일명>.ocr.txt`로 남겨 두어, 같은 파일을 다시 읽을 때 LLM을 또 부르지 않는다. 서류 검증 팀과 토론 팀이 동시에 읽어도 한 번만 부른다.
- 한도 : 이미지(쪽) 10장, 이미지 하나 4MB. 넘으면 그 접수는 실패로 끝난다.
- Google Drive에서 가져온 이력서는 이 경로를 거치지 않고 Drive가 뽑아 준 글자를 쓴다.

**[참고] 에이전트 설계 방침**

- 학습 목적이므로 생년월일, 전화번호 같은 칸을 만들지 않는다. 받으면 보관과 삭제 책임이 따라와 위험 부담이 크다.
  - 따라서 담당자는 별도의 로그인 없이 토큰 하나로 인증되며 환경 변수 `STAFF_TOKEN`(16자 이상)을 `Authorization: Bearer`로 보내면 통과한다.
- 지원자는 접수 ID로 구분한다. 지원자 이름은 모델이 이력서에서 뽑은 값이라 겹치거나 틀릴 수 있다. 담당자의 후처리가 필요하다.
  - 제출마다 서버가 무작위 접수 ID를 발급하고, 기록과 결과 문서를 이 ID로 묶습니다.
- 같은 파일은 다시 심사하지 않는다. 직무(또는 공고)와 파일 내용의 해시가 같으면 기존 접수 ID를 돌려준다. 실패한 접수는 중복으로 보지 않는다.
  - 지원자의 요청을 제한한다. IP당 분당 횟수를 넘으면 `429`, 동시에 도는 심사 자리가 없으면 `503`을 돌려준다. (`Retry-After` 포함)

<br>

## 프로젝트 화면

- 화면은 탭 두 개로 나뉜다. 담당자 토큰을 넣고 연결하면 접수 목록과 진행 화면에 작업 수행 과정이 표현된다.
- 헤더의 **Notion** 버튼은 결과가 쌓이는 Notion 데이터베이스로 가는 링크이고 `.env`에 `NOTION_DB_URL`이 있을 때만 보인다.

- **서류 심사** : ① 서류 입력(채용 중인 직무 선택, 파일 올리기 또는 Google Drive에서 선택, 연봉 검사 켜기/끄기) → ② 지원서 접수 목록 → ③ 진행 상황 → ④ 판단 내용(점수, 토론, 합의 결과, 면접 질문)
- **채용 공고** : 공고를 등록하고 고치는 화면. 공고 본문은 심사위원 프롬프트에 들어가지만 서류 검증(사실 추출)에는 들어가지 않는다.

![시연 화면](docs/scenario.gif)

<br>

## 프로젝트 실행방법

### 준비하기

- Go 1.27 이상
- 개발 환경 : Windows + Git Bash + Podman
- LLM API 키와 주소 : OpenAI 모델 호환. 다른 형식의 서비스는 `internal/llm/`에 호출 구현을 추가해야 한다.

### 시작하기

1. `.env.example`을 복사해 `.env`를 만들고 빈칸을 채운다. 서버와 도구는 시작할 때 `.env`를 자동으로 읽는다.

2. **담당자 토큰 생성** : 16자 이상의 무작위 문자열을 만들어 `.env`의 `STAFF_TOKEN`에 넣어야 화면과 API가 작동한다.

   ```
   openssl rand -hex 16
   ```

3. **Postgres DB 생성** : `deploy/hr-pg.env.example.yaml`을 `deploy/hr-pg.env.yaml`로 복사해 `.env`의 `POSTGRES_USER`, `POSTGRES_PASSWORD`, `POSTGRES_DB`와 같은 값을 채우고 아래 명령어를 한 번만 실행한다.

   ```
   podman kube play --replace deploy/hr-pg.env.yaml deploy/hr-pg.yaml
   ```

   `DATABASE_URL`은 `postgres://사용자:비밀번호@127.0.0.1:5432/DB이름` 형식이다. 끄려면 `podman kube down deploy/hr-pg.yaml` (데이터 볼륨 `hr-pg-data`는 남는다).

4. **Langfuse 생성·연결**: `bash deploy/langfuse/init-secrets.sh`로 비밀 값을 만든 뒤 `podman kube play --replace deploy/langfuse/.env.secret.yaml deploy/langfuse/langfuse.yaml`. 화면(http://localhost:3000)에서 만든 프로젝트의 키를 `.env`의 `LANGFUSE_PUBLIC_KEY`, `LANGFUSE_SECRET_KEY`에 넣고 `go run ./cmd/prompt-seed`로 프롬프트를 올린다.

- 프롬프트 파일을 고친 뒤에는 이 명령을 다시 실행해야 Langfuse에 반영된다. Langfuse 화면에서 직접 고쳐도 된다.

- 본 프로젝트에서는 학습 및 개발 목적으로 Langfuse를 클라우드 서비스가 아닌 로컬 인프라로 사용한다.

5. **실행** : Postgres와 Langfuse를 켜고, 연봉 MCP 서버를 같이 띄운 뒤, 서버를 실행하는 스크립트를 켠다.

   ```
   bash scripts/dev-up.sh
   ```

6. http://127.0.0.1:8080 을 열고 위에서 만든 담당자 토큰으로 연결한다.

<br>

### Notion과 Google Drive 연결 (선택)

- **Notion** : `go run ./cmd/notion-login`으로 로그인하고, `go run ./cmd/notion-setup`(`-parent 페이지ID`로 위치 지정, 생략하면 워크스페이스 최상위)으로 결과 DB를 만든다. 출력된 데이터 소스 ID를 `.env`의 `NOTION_DATA_SOURCE_ID`에 넣는다. 화면의 Notion 버튼을 쓰려면 DB 주소를 `NOTION_DB_URL`에 넣는다. 로그인 정보는 `.tokens/`에 저장된다.

- **Google Drive** : Google Cloud 콘솔에서 데스크톱 OAuth 클라이언트를 만들어 `GOOGLE_CLIENT_ID`, `GOOGLE_CLIENT_SECRET`을 넣고 `go run ./cmd/drive-login`으로 로그인한다. `GOOGLE_DRIVE_FOLDER_ID`를 채우면 그 폴더(하위 포함)의 파일만 목록에 나온다.

<br>

## 프로젝트 한계점

- `DATABASE_URL`이 없으면 접수 기록, 중복 표, 조회 코드의 해시가 메모리에만 있어 서버를 끄면 데이터가 사라진다.
- 프록시 뒤에서는 모든 요청이 한 IP로 보이고, 일부러 IP를 바꾸거나 파일을 한 글자씩 바꿔 내는 남용은 막지 못한다.
- HTTPS가 없고 인증이 토큰 하나(담당자별 계정, 권한, 열람 기록 없음)라서 로컬에서만 실행해야 한다.
- 심사 결과를 사람이 확인·승인하는 단계가 없다.
- 이미지 PDF의 글자 인식은 이미지마다 LLM을 한 번 부르고(쪽 수 상한 있음), 스캔 품질에 따라 틀릴 수 있다. PDF 안의 JPEG만 읽으며 다른 방식의 이미지(원본 비트맵, JPEG2000)는 읽지 못한다. 이미지를 지원하지 않는 모델이면 이 단계에서 실패한다.
