"use strict";
// 담당자 화면. 서버 API(/v1/...)를 부른다. 담당자 토큰은 이 변수에만 있고 저장하지 않는다(새로고침하면 다시 넣는다).
const $ = (id) => document.getElementById(id);
const esc = (s) =>
  String(s).replace(
    /[&<>"']/g,
    (c) =>
      ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" })[
        c
      ],
  );
let TOKEN = "",
  JOBS = [],
  JOBDETAIL = {},
  SUBS = [],
  DETAIL = {},
  SEL = "",
  JSEL = "",
  timer = 0,
  lastSig = "";

async function call(method, path, { body, json, staff } = {}) {
  const h = {};
  if (staff) h.Authorization = "Bearer " + TOKEN;
  if (json !== undefined) {
    h["Content-Type"] = "application/json";
    body = JSON.stringify(json);
  }
  try {
    const r = await fetch(path, { method, headers: h, body });
    let data = null;
    if (r.status !== 204) {
      try {
        data = await r.json();
      } catch (e) {
        /* 본문 없음 */
      }
    }
    return { ok: r.ok, status: r.status, data };
  } catch (e) {
    return {
      ok: false,
      status: 0,
      data: { error: "서버에 연결하지 못했습니다" },
    };
  }
}
const errText = (r) =>
  (r.data && r.data.error) || "요청에 실패했습니다 (" + r.status + ")";
function say(id, text, kind) {
  const el = $(id);
  el.textContent = text;
  el.className =
    (el.className.match(/^\S+/) || ["msg"])[0] + (kind ? " " + kind : "");
}

// ---- 단계와 책상 ----
const STAGES = [
  ["queued", "대기"],
  ["intake", "접수"],
  ["review", "토론"],
  ["consensus", "합의"],
  ["publish", "발행"],
  ["done", "완료"],
];
const DESKS = [
  {
    id: "verify",
    name: "서류 접수",
    x: 102,
    y: 120,
    ic: "#4b8bff",
    g: "≡",
    work: ["intake"],
    after: 1,
  },
  {
    id: "tech",
    name: "실무 리드",
    x: 272,
    y: 120,
    ic: "#e5546f",
    g: "⌘",
    work: ["review"],
    after: 2,
  },
  {
    id: "hr",
    name: "인사 담당",
    x: 442,
    y: 120,
    ic: "#34b25a",
    g: "♥",
    work: ["review"],
    after: 2,
  },
  {
    id: "cons",
    name: "합의",
    x: 102,
    y: 365,
    ic: "#e8a31c",
    g: "◐",
    work: ["consensus"],
    after: 3,
  },
  {
    id: "pub",
    name: "발행",
    x: 272,
    y: 365,
    ic: "#8f5cf0",
    g: "✓",
    work: ["publish"],
    after: 4,
  },
];
const IDX = Object.fromEntries(STAGES.map((s, i) => [s[0], i]));
// 실패한 노드가 어느 책상, 어느 단계인지. (실패한 이유 글은 서버가 내려 주지 않는다)
const FAILNODE = {
  main_supervisor: { desk: "verify", label: "접수 단계" },
  teams: { desk: "tech", label: "토론·검증 단계" },
  debate_retry: { desk: "tech", label: "재심의 토론 단계" },
  consensus: { desk: "cons", label: "합의 단계" },
  publish_notion: { desk: "pub", label: "발행 단계" },
  _: { desk: "verify", label: "심사 중" },
};
const stTxt = {
  done: "완료",
  running: "진행",
  failed: "실패",
  pending: "대기",
};
// daisyUI 배지: 상태(진행 파랑, 완료 주황, 실패 빨강, 대기 회색), 판정(합격 초록, 조건부합격 보라, 불합격 빨강)
const BADGE_ST = { running: "badge-info", done: "badge-warning", failed: "badge-error", pending: "badge-ghost" };
const BADGE_DEC = { pass: "badge-success", hold: "badge-secondary", fail: "badge-error" };
const stBadge = (s) => `<span class="badge badge-sm badge-soft ${BADGE_ST[s]}">${stTxt[s]}</span>`;
const decBadge = (d) => `<span class="badge badge-sm badge-soft ${BADGE_DEC[decCls(d)] || "badge-secondary"}">${esc(d)}</span>`;
const decCls = (d) =>
  d === "합격"
    ? "pass"
    : d === "불합격"
      ? "fail"
      : d === "조건부합격"
        ? "hold"
        : "";

function deskState(d, m) {
  if (m.stage === "failed") {
    if (d.id === m.failDesk) return "fail";
    return d.after < IDX[DESKS.find((x) => x.id === m.failDesk).work[0]]
      ? "done"
      : "idle";
  }
  if (m.stage === "done") return "done";
  // 병렬 구간(teams): 서류 접수 책상은 verify_team, 토론 책상들은 debate_team 이 끝나는 대로 끝남으로 보인다.
  // (단계는 묶음 전체가 끝나야 바뀌므로 갈래 기록으로 따로 본다)
  if (m.inTeams && ["verify", "tech", "hr"].includes(d.id))
    return m.branches.includes(d.id === "verify" ? "verify_team" : "debate_team") ? "done" : "work";
  if (d.work.includes(m.stage)) return "work";
  return IDX[m.stage] > d.after ? "done" : "idle";
}
// 도트 스프라이트: 상태에 맞는 프레임을 시트에서 고른다 (chr.png: 프레임 7 x 5명, dsk.png: 프레임 7)
const CH_FRAME = {
  work: (t) => (t % 6 === 5 ? 2 : t % 2),
  done: (t) => 3 + (t % 2),
  idle: () => 5,
  fail: () => 6,
};
const DK_FRAME = {
  work: (t) => t % 4,
  done: () => 5,
  idle: () => 4,
  fail: () => 6,
};
let TICK = 0;
function animate(t) {
  document.querySelectorAll(".desk").forEach((d) => {
    const s = d.dataset.st,
      c = d.querySelector(".chr"),
      k = d.querySelector(".dsk");
    c.style.backgroundPosition =
      "-" +
      ((CH_FRAME[s] || CH_FRAME.idle)(t) * 400 + +c.dataset.p * 80) +
      "px 0";
    k.style.backgroundPosition =
      "-" + (DK_FRAME[s] || DK_FRAME.idle)(t) * 136 + "px 0";
  });
}
setInterval(() => animate(++TICK), 450);

// 사무실 꾸미기. 그림은 4배 확대(책상과 같은 배율)한다. [이름, 원본 가로, 원본 세로, x, y] 의 x,y 는 stage(책상 묶음) 기준 px.
const WALL = [["window", 30, 13], ["poster", 9, 13], ["wall_clock", 9, 9], ["whiteboard", 25, 18], ["window", 30, 13]];
const DECO = [
  ["floor_lamp", 8, 22, -42, 128],
  ["water_cooler", 10, 19, 492, 134],
  ["sofa_blue", 32, 16, 330, 300],
  ["cat_sleep", 11, 7, 378, 288],
  ["plant_big", 14, 21, 468, 282],
  ["coffee_station", 28, 20, 398, 392],
];
const spr = (n, w, h, pos = "") => `<img class="sp" src="office/${n}.png" alt="" style="width:${w * 4}px;height:${h * 4}px;${pos}">`;
function office(el, m) {
  let h = "";
  for (const d of DESKS) {
    const s = deskState(d, m),
      label = { work: "심사 중", done: "끝남", idle: "대기", fail: "실패" }[s];
    let bub;
    if (s === "done" && m.say[d.id])
      bub = `<div class="bubble txt" style="--ic:${d.ic}"><span class="ic">${d.g}</span><span class="t">${esc(m.say[d.id])}</span></div>`;
    else if (s === "fail")
      bub = `<div class="bubble txt fail" style="--ic:#d33"><span class="ic">!</span><span class="t">${esc(m.failMsg)}</span></div>`;
    else
      bub = `<div class="bubble" style="--ic:${d.ic};--p:${s === "done" ? "100%" : "0%"}"><span class="ic">${d.g}</span><span class="bar"><b></b></span></div>`;
    h += `<div class="desk ${s}" data-st="${s}" style="left:${d.x - 102}px;top:${d.y}px">${bub}
     <div class="chr" data-p="${DESKS.indexOf(d)}"></div><div class="dsk"></div>
     <div class="lab"><span class="nm">${d.name}</span><span class="chip c-${s}">${label}</span></div></div>`;
  }
  const wall = '<div class="wall">' + WALL.map(([n, w, hh]) => spr(n, w, hh)).join("") + "</div>";
  const deco = DECO.map(([n, w, hh, x, y]) => spr(n, w, hh, `position:absolute;left:${x}px;top:${y}px`)).join("");
  el.innerHTML = wall + '<div class="stage">' + deco + h + "</div>"; // 책상 묶음(x 102~578)의 폭이 stage 폭(476)이라 x 에서 102 를 빼 stage 안에 놓는다. stage 가 사무실 가운데에 온다
  animate(TICK);
}
// 가로 점 스테퍼(ReUI 의 Compact Inline 모양): 단계마다 점과 이름, 점 사이에 연결선.
// 지나간 단계는 주황 점+체크, 지금 단계는 파란 점+도는 점선 고리, 앞으로 올 단계는 회색 점선 고리, 실패한 단계는 빨간 점. 연결선은 끝난 구간만 주황.
const RING =
  '<svg viewBox="0 0 16 16" aria-hidden="true"><circle cx="8" cy="8" r="4.5" fill="none" stroke="currentColor" stroke-width="1.6" stroke-dasharray="3 1" pathLength="28"/></svg>';
const CHECK =
  '<svg viewBox="0 0 16 16" aria-hidden="true"><path d="M4.6 8.6l2.4 2.4 4.4-5" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round"/></svg>';
function steps(el, stage, failStage) {
  const failed = stage === "failed",
    all = stage === "done", // 완료면 마지막 단계까지 전부 끝난 것
    cur = failed ? IDX[failStage] : IDX[stage];
  const kind = (i) =>
    failed
      ? i < cur
        ? "done"
        : i === cur
          ? "bad"
          : "todo"
      : all || i < cur
        ? "done"
        : i === cur
          ? "cur"
          : "todo";
  el.innerHTML =
    '<ol class="dots">' +
    STAGES.map(([, n], i) => {
      const k = kind(i);
      const ind = k === "done" ? CHECK : k === "bad" ? "!" : RING;
      // 연결선: 앞뒤가 다 끝났으면 주황, 앞만 끝났으면 주황에서 회색으로 번지게, 아니면 회색
      const nx = i < STAGES.length - 1 ? kind(i + 1) : "",
        conn = nx
          ? `<li class="conn${k !== "done" ? "" : nx === "done" ? " done" : " half"}" aria-hidden="true"></li>`
          : "";
      return `<li class="dot ${k}"><span class="ind${k === "cur" ? " spin" : ""}">${ind}</span><span class="lbl">${n}</span></li>${conn}`;
    }).join("") +
    "</ol>";
}
const failStageOf = (m) => DESKS.find((d) => d.id === m.failDesk).work[0];

// ---- 서버 응답(목록 항목 + 상세)을 화면 모양으로 ----
function model(it, d) {
  const nm = (d && d.applicant_name) || it.applicant_name; // 병렬 구간에서 먼저 끝난 갈래의 이름도 상세에는 이미 있다
  const m = {
    name: nm || "(이름 확인 중)",
    job: it.role,
    status: it.status,
    stage: it.stage,
    dec: it.final_decision || "—",
    say: {},
    full: {},
    q: [],
    failDesk: "verify",
    failMsg: "",
    inTeams: !!(d && d.in_teams),
    branches: (d && d.branches_done) || [],
  };
  if (it.status === "failed") {
    const f = FAILNODE[d && d.failed_at] || FAILNODE._;
    m.failDesk = f.desk;
    m.failMsg = "실패: " + f.label;
    m.failLabel = f.label;
  }
  if (!d) return m;
  const last = (sp) => {
    const x = (d.debate_log || []).filter((y) => y.speaker === sp).pop();
    return x ? x.content : "";
  };
  const sal = typeof d.salary_check === "string" ? d.salary_check : "";
  m.full.sal = sal || "기록 없음";
  if (nm)
    m.say.verify = [
      m.name,
      d.years_of_exp ? d.years_of_exp + "년차" : "경력 미확인",
      sal ? "연봉 " + sal.split(":")[0] : "",
    ]
      .filter(Boolean)
      .join(" · ");
  m.full.tech = last("tech");
  m.full.hr = last("hr");
  if (m.full.tech) m.say.tech = m.full.tech;
  if (m.full.hr) m.say.hr = m.full.hr;
  if (it.final_decision) {
    const agree = it.is_consensus ? "의견 일치" : "의견 불일치";
    m.say.cons = it.final_decision + " (" + agree + ")";
    m.full.cons =
      "결정: " +
      it.final_decision +
      " (" +
      agree +
      (d.reconciliation_attempts
        ? ", 재심의 " + d.reconciliation_attempts + "회"
        : "") +
      ")" +
      ((d.conflict_reasons || []).length
        ? ". 쟁점: " + d.conflict_reasons.join(" / ")
        : "");
  }
  m.q = d.interview_questions || [];
  if (it.status === "done") m.say.pub = "면접 질문 발행 완료";
  return m;
}

function render(it, d) {
  const m = model(it, d);
  office($("office2"), m);
  steps($("steps2"), m.stage, failStageOf(m));
  const row = (t, x, wide) =>
    `<div class="note${wide ? " wide" : ""}"><small>${t}</small>${esc(x)}</div>`;
  let body;
  if (m.status === "running" || m.status === "pending")
    body = row("진행", "토론 단계가 끝나면 의견이 여기에 나옵니다.");
  else if (m.status === "failed")
    body = row("실패", m.failLabel + "에서 멈췄습니다.");
  else
    body =
      row("실무 리드", m.full.tech || "—") +
      row("인사 담당", m.full.hr || "—") +
      row("합의", m.full.cons || "—") +
      row("연봉 확인", m.full.sal) +
      row(
        "면접 질문",
        m.q.length ? m.q.map((x, i) => i + 1 + ". " + x).join("\n") : "—",
        1,
      );
  const chip =
    m.status === "done" && m.dec !== "—"
      ? decBadge(m.dec)
      : "";
  $("detail").innerHTML =
    `<div class="dh"><b class="dn">${esc(m.name)}</b><span class="dj">· ${esc(m.job)}</span> ${stBadge(m.status)}${chip}</div>${body}`;
}
// 고른 접수가 없을 때: 직원들이 자리에서 졸고 있는 사무실(전부 대기)
function clearPanels() {
  office($("office2"), { stage: "queued", say: {}, failDesk: "verify" });
  steps($("steps2"), "queued", "intake");
  $("detail").innerHTML =
    '<div class="empty">접수 목록에서 지원자를 고르거나, 이력서를 올려 심사를 시작하세요.</div>';
  lastSig = "";
}

// ---- ② 접수 목록 ----
const two = (n) => String(n).padStart(2, "0");
function fmt(iso) {
  const t = new Date(iso);
  return [
    t.getFullYear() + "-" + two(t.getMonth() + 1) + "-" + two(t.getDate()),
    two(t.getHours()) + ":" + two(t.getMinutes()),
  ];
}
function renderRows() {
  const q = $("fq").value.trim(),
    rows = $("rows");
  const shown = SUBS.filter((r) => !q || (r.applicant_name || "").includes(q));
  rows.innerHTML =
    shown
      .map((r) => {
        const [day, hm] = fmt(r.created_at),
          dec = r.final_decision || "—";
        return (
          `<tr class="cl${r.thread_id === SEL ? " sel" : ""}" data-id="${esc(r.thread_id)}"><td>${esc(r.applicant_name || "(이름 확인 중)")}<small class="jn">${esc(r.role)}</small></td>` +
          `<td class="ctr">${stBadge(r.status)}</td><td class="ctr">${dec === "—" ? "—" : decBadge(dec)}</td><td class="tm"><span>${day}</span><b>${hm}</b></td></tr>`
        );
      })
      .join("") ||
    `<tr><td colspan="4" class="empty">${TOKEN ? "조건에 맞는 접수가 없습니다" : "담당자 토큰을 연결하면 접수 목록이 보입니다"}</td></tr>`;
  $("cnt").textContent = q
    ? shown.length + " / " + SUBS.length + "건"
    : SUBS.length + "건";
  rows.querySelectorAll("tr.cl").forEach(
    (tr) =>
      (tr.onclick = () => {
        lastSig = "";
        pick(tr.dataset.id);
      }),
  );
}
async function pick(id) {
  SEL = id;
  document
    .querySelectorAll("#rows tr.cl")
    .forEach((tr) => tr.classList.toggle("sel", tr.dataset.id === id));
  const it = SUBS.find((s) => s.thread_id === id);
  if (!it) {
    clearPanels();
    return;
  }
  let d = DETAIL[id];
  if (!d) {
    const r = await call(
      "GET",
      "/v1/staff/submissions/" + encodeURIComponent(id),
      { staff: true },
    );
    if (!r.ok) {
      authProblem(r);
      return;
    }
    d = r.data;
    if (it.status === "done" || it.status === "failed") DETAIL[id] = d; // 끝난 건은 다시 안 받는다
  }
  if (SEL !== id) return; // 기다리는 사이 다른 행을 눌렀다
  const sig = JSON.stringify([it, d]);
  if (sig !== lastSig) {
    lastSig = sig;
    render(it, d);
  }
}
function authProblem(r) {
  if (r.status === 401) {
    TOKEN = "";
    say("tokmsg", "토큰이 맞지 않습니다", "err");
  } else if (r.status === 404)
    say(
      "tokmsg",
      "서버에 담당자 토큰(STAFF_TOKEN)이 설정돼 있지 않습니다",
      "err",
    );
  else if (r.status === 429)
    say("tokmsg", "시도가 너무 많습니다. 잠시 뒤 다시 해 주세요", "err");
  else say("tokmsg", errText(r), "err");
  SUBS = [];
  renderRows();
  clearPanels();
}
async function refreshList() {
  clearTimeout(timer);
  if (!TOKEN) {
    SUBS = [];
    renderRows();
    clearPanels();
    return;
  }
  const fj = $("fjob").value;
  const r = await call(
    "GET",
    "/v1/staff/submissions?limit=200" +
      (fj ? "&job_id=" + encodeURIComponent(fj) : ""),
    { staff: true },
  );
  if (!r.ok) {
    authProblem(r);
    return;
  }
  say("tokmsg", "연결됨", "");
  SUBS = r.data.submissions;
  if (!SUBS.some((s) => s.thread_id === SEL))
    SEL = SUBS.length ? SUBS[0].thread_id : "";
  renderRows();
  await pick(SEL);
  if (SUBS.some((s) => s.status === "running" || s.status === "pending"))
    timer = setTimeout(refreshList, 2000); // 끝날 때까지 2초마다
}

// ---- ① 서류 입력 ----
function pickFile(f) {
  if (!f) return;
  const ext = f.name.toLowerCase().slice(f.name.lastIndexOf("."));
  if (ext !== ".txt" && ext !== ".pdf") {
    say("submsg", ".txt 또는 .pdf 파일만 받습니다", "err");
    return;
  }
  if (f.size > 5 << 20) {
    say("submsg", "파일이 너무 큽니다 (최대 5MB)", "err");
    return;
  }
  const dt = new DataTransfer();
  dt.items.add(f);
  $("file").files = dt.files;
  $("fname").textContent = f.name;
  $("drivefile").value = ""; // 파일과 Drive 중 하나만 쓴다
  $("drivepicked").textContent = "";
  say("submsg", "", "");
}
$("drop").onclick = () => $("file").click();
$("file").onchange = () => pickFile($("file").files[0]);
$("drop").ondragover = (e) => {
  e.preventDefault();
  $("drop").classList.add("over");
};
$("drop").ondragleave = () => $("drop").classList.remove("over");
$("drop").ondrop = (e) => {
  e.preventDefault();
  $("drop").classList.remove("over");
  pickFile(e.dataTransfer.files[0]);
};
// ---- Drive 에서 고르기 ----
let driveTimer;
async function loadDrive() {
  const list = $("drivelist");
  list.textContent = "불러오는 중…";
  const r = await call(
    "GET",
    "/v1/staff/drive/files?q=" + encodeURIComponent($("driveq").value.trim()),
    { staff: true },
  );
  list.textContent = "";
  if (!r.ok) {
    list.textContent = r.status === 401 ? "토큰이 맞지 않습니다" : errText(r);
    return;
  }
  if (!r.data.files.length) {
    list.textContent = "파일이 없습니다";
    return;
  }
  for (const f of r.data.files) {
    const li = document.createElement("li"),
      b = document.createElement("button");
    b.type = "button";
    const t = document.createElement("span");
    t.textContent = f.title;
    const m = document.createElement("small");
    m.textContent =
      (f.mimeType || "").replace(/^application\/(vnd\.google-apps\.)?/, "") +
      (f.modifiedTime ? " · " + f.modifiedTime.slice(0, 10) : "");
    b.append(t, m);
    b.onclick = () => {
      $("drivefile").value = f.id;
      $("drivepicked").textContent = "선택한 Drive 파일: " + f.title;
      $("file").value = ""; // 파일과 Drive 중 하나만 쓴다
      $("fname").textContent = "파일 선택";
      $("drivebox").hidden = true;
    };
    li.append(b);
    list.append(li);
  }
}
$("drivepick").onclick = () => {
  if (!TOKEN) {
    say("submsg", "Drive 파일 목록을 보려면 먼저 담당자 토큰을 연결하세요", "err");
    return;
  }
  say("submsg", "");
  const box = $("drivebox");
  box.hidden = !box.hidden;
  if (!box.hidden) loadDrive();
};
$("driveq").oninput = () => {
  clearTimeout(driveTimer);
  driveTimer = setTimeout(loadDrive, 350);
};
$("submit").onclick = async () => {
  const job = $("jobsel").value,
    f = $("file").files[0];
  if (!job) {
    say("submsg", "먼저 공고 탭에서 공고를 등록하세요", "err");
    return;
  }
  const drive = $("drivefile").value.trim();
  if (!f && !drive) {
    say("submsg", "이력서 파일을 올리거나 Drive 에서 고르세요", "err");
    return;
  }
  if (f && drive) {
    say("submsg", "파일과 Drive 링크 중 하나만 쓰세요", "err");
    return;
  }
  if (drive && !TOKEN) {
    say("submsg", "Drive 에서 가져오려면 먼저 담당자 토큰을 연결하세요", "err");
    return;
  }
  const skip = !$("salchk").checked;
  if (skip && !TOKEN) {
    say("submsg", "연봉 검사를 끄려면 먼저 담당자 토큰을 연결하세요", "err");
    return;
  }
  $("submit").disabled = true;
  let r;
  if (drive) {
    r = await call("POST", "/v1/staff/submissions", {
      staff: true,
      json: { job_id: job, drive_file: drive, skip_salary: skip },
    });
  } else {
    const fd = new FormData();
    fd.append("job_id", job);
    fd.append("file", f);
    if (skip) fd.append("skip_salary", "1");
    r = await call("POST", "/v1/candidate/screen", { body: fd, staff: skip });
  }
  $("submit").disabled = false;
  if (r.status !== 202) {
    say("submsg", errText(r), "err");
    return;
  }
  $("file").value = "";
  $("drivefile").value = "";
  $("drivepicked").textContent = "";
  $("fname").textContent = "파일 선택";
  say(
    "submsg",
    TOKEN
      ? "접수했습니다. 오른쪽에서 진행을 확인하세요"
      : "접수했습니다. 진행을 보려면 담당자 토큰을 연결하세요",
    "ok",
  );
  SEL = r.data.thread_id;
  lastSig = "";
  if ($("fjob").value && $("fjob").value !== job) $("fjob").value = ""; // 새 접수가 필터에 가려지지 않게
  refreshList();
};

// ---- 공고 ----
async function jobDetail(id) {
  if (!JOBDETAIL[id]) {
    const r = await call("GET", "/v1/jobs/" + encodeURIComponent(id));
    if (!r.ok) return null;
    JOBDETAIL[id] = r.data;
  }
  return JOBDETAIL[id];
}
function fillSelects() {
  const sel = $("jobsel"),
    f = $("fjob"),
    keepS = sel.value,
    keepF = f.value;
  sel.innerHTML = JOBS.map(
    (j) => `<option value="${esc(j.job_id)}">${esc(j.title)}</option>`,
  ).join("");
  f.innerHTML =
    '<option value="">전체 공고</option>' +
    JOBS.map(
      (j) => `<option value="${esc(j.job_id)}">${esc(j.title)}</option>`,
    ).join("");
  if (JOBS.some((j) => j.job_id === keepS)) sel.value = keepS;
  if (JOBS.some((j) => j.job_id === keepF)) f.value = keepF;
}
function renderJobList() {
  $("joblist").innerHTML = JOBS.length
    ? '<ul class="menu joblist">' +
      JOBS.map(
        (j) =>
          `<li><button type="button" class="${j.job_id === JSEL ? "menu-active" : ""}" data-id="${esc(j.job_id)}"><b>${esc(j.title)}</b><small>${fmt(j.created_at)[0]} 등록</small></button></li>`,
      ).join("") +
      "</ul>"
    : '<div class="empty">등록된 공고가 없습니다</div>';
  document.querySelectorAll("#joblist button").forEach(
    (el) =>
      (el.onclick = () => {
        JSEL = el.dataset.id;
        say("jmsg", "", "");
        fillForm();
      }),
  );
}
async function fillForm() {
  const j = JSEL ? await jobDetail(JSEL) : null;
  $("jt").value = j ? j.title : "";
  $("jb").value = j ? j.description : "";
  $("jreg").textContent = j ? "수정" : "등록";
  $("jhead").textContent = j ? "공고 수정" : "공고 등록";
  $("jnew").hidden = !j;
  renderJobList();
}
async function loadJobs() {
  const r = await call("GET", "/v1/jobs?limit=200");
  if (!r.ok) return;
  JOBS = r.data.jobs;
  fillSelects();
  renderJobList();
}
$("jnew").onclick = () => {
  JSEL = "";
  say("jmsg", "", "");
  fillForm();
};
$("jreg").onclick = async () => {
  const t = $("jt").value.trim(),
    b = $("jb").value.trim();
  if (!TOKEN) {
    say("jmsg", "담당자 토큰을 먼저 연결하세요", "err");
    return;
  }
  if (!t || !b || [...t].length > 100 || [...b].length > 8000) {
    say("jmsg", "제목(1~100자)과 내용(1~8000자)을 확인하세요", "err");
    return;
  }
  const editing = JSEL !== "";
  const r = editing
    ? await call("PUT", "/v1/staff/jobs/" + encodeURIComponent(JSEL), {
        json: { title: t, description: b },
        staff: true,
      })
    : await call("POST", "/v1/staff/jobs", {
        json: { title: t, description: b },
        staff: true,
      });
  if (!r.ok) {
    say("jmsg", errText(r), "err");
    return;
  }
  if (editing) delete JOBDETAIL[JSEL];
  else JSEL = r.data.job_id;
  say(
    "jmsg",
    editing
      ? "수정했습니다. 이미 접수한 서류에는 영향이 없어요"
      : "등록했습니다. ① 지원 공고에서 고를 수 있어요",
    "ok",
  );
  await loadJobs();
  fillForm();
};

// ---- 연결, 필터, 탭 ----
async function loadLinks() {
  const r = await call("GET", "/v1/staff/links", { staff: true });
  const u = r.ok && r.data ? r.data.notion_db_url : "";
  $("notionlink").hidden = !u || !u.startsWith("https://");
  if (!$("notionlink").hidden) $("notionlink").href = u;
}
$("connect").onclick = () => {
  TOKEN = $("token").value.trim();
  if (!TOKEN) {
    say("tokmsg", "토큰을 넣으세요", "err");
    return;
  }
  say("tokmsg", "연결 중…", "");
  lastSig = "";
  refreshList();
  loadLinks();
};
$("token").onkeydown = (e) => {
  if (e.key === "Enter") $("connect").click();
};
$("fjob").onchange = () => {
  SEL = "";
  lastSig = "";
  refreshList();
};
$("fq").oninput = renderRows;
$("tgl").onclick = () => {
  const c = document.querySelector(".a-list");
  c.classList.toggle("collapsed");
  $("tgl").textContent = c.classList.contains("collapsed") ? "펼치기" : "접기";
};
document.querySelectorAll("#pages [data-v]").forEach(
  (b) =>
    (b.onclick = () => {
      document
        .querySelectorAll("#pages .tab")
        .forEach((x) => x.classList.remove("tab-active"));
      b.classList.add("tab-active");
      document
        .querySelectorAll(".view")
        .forEach((v) => v.classList.remove("on"));
      $("v-" + b.dataset.v).classList.add("on");
    }),
);
renderRows();
clearPanels();
fillForm();
loadJobs();
