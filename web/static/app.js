const CDN = {
  chessjs: "https://cdn.jsdelivr.net/npm/chess.js@1.4.0/dist/esm/chess.js",
  chessboard: "https://cdn.jsdelivr.net/npm/cm-chessboard@8.15.8/src/Chessboard.js",
  markers: "https://cdn.jsdelivr.net/npm/cm-chessboard@8.15.8/src/extensions/markers/Markers.js",
  promotion:
    "https://cdn.jsdelivr.net/npm/cm-chessboard@8.15.8/src/extensions/promotion-dialog/PromotionDialog.js",
  assets: "https://cdn.jsdelivr.net/npm/cm-chessboard@8.15.8/assets/",
};

const dom = {
  engineChip: document.querySelector("#engine-chip"),
  engineDot: document.querySelector("#engine-dot"),
  engineLabel: document.querySelector("#engine-label"),

  gameStatus: document.querySelector("#game-status"),
  board: document.querySelector("#chessboard"),
  boardFallback: document.querySelector("#board-fallback"),
  boardMessage: document.querySelector("#board-message"),
  flipBoard: document.querySelector("#flip-board"),

  hint: document.querySelector("#hint"),
  analyze: document.querySelector("#analyze"),
  takeback: document.querySelector("#takeback"),
  reset: document.querySelector("#reset"),

  evalBar: document.querySelector("#eval-bar"),
  evalWhite: document.querySelector("#eval-white"),
  evalLabel: document.querySelector("#eval-label"),

  tutorMeta: document.querySelector("#tutor-meta"),
  tutorBest: document.querySelector("#tutor-best"),
  tutorEval: document.querySelector("#tutor-eval"),
  tutorPv: document.querySelector("#tutor-pv"),
  tutorOutput: document.querySelector("#tutor-output"),
  tutorPlaceholder: document.querySelector("#tutor-placeholder"),
  tutorText: document.querySelector("#tutor-text"),
  tutorCaret: document.querySelector("#tutor-caret"),
  tutorStatus: document.querySelector("#tutor-status"),

  moveCount: document.querySelector("#move-count"),
  history: document.querySelector("#history"),

  saveName: document.querySelector("#save-name"),
  saveGame: document.querySelector("#save-game"),
  refreshGames: document.querySelector("#refresh-games"),
  savedGames: document.querySelector("#saved-games"),
};

const state = {
  mods: null,
  chess: null,
  board: null,
  snapshot: null,
  games: [],
  actionLock: false,
  tutorStreaming: false,
  tutorController: null,
  tutorStopMessage: "",
  evalController: null,
  orientation: "white",
};

function setBoardMessage(message, isError = false) {
  dom.boardMessage.textContent = message || "";
  dom.boardMessage.classList.toggle("is-error", Boolean(isError));
}

function setTutorStatus(message, isError = false) {
  dom.tutorStatus.textContent = message || "";
  dom.tutorStatus.classList.toggle("is-error", Boolean(isError));
}

function setEngineState(kind, label) {
  dom.engineDot.className = `dot dot--${kind}`;
  dom.engineLabel.textContent = label;
}

function showBoardFallback(message) {
  dom.boardFallback.hidden = false;
  dom.boardFallback.textContent = message;
}

async function api(path, { method = "GET", body, signal } = {}) {
  const options = {
    method,
    signal,
    headers: { Accept: "application/json" },
  };
  if (body !== undefined) {
    options.headers["Content-Type"] = "application/json";
    options.body = JSON.stringify(body);
  }

  const response = await fetch(path, options);
  if (response.status === 204) return null;

  const payload = await response.json().catch(() => null);
  if (!response.ok) {
    throw new Error(payload?.error || `HTTP ${response.status}`);
  }
  return payload;
}

async function loadLibraries() {
  const [chessModule, boardModule, markersModule, promotionModule] = await Promise.all([
    import(CDN.chessjs),
    import(CDN.chessboard),
    import(CDN.markers),
    import(CDN.promotion),
  ]);

  return {
    Chess: chessModule.Chess,
    Chessboard: boardModule.Chessboard,
    COLOR: boardModule.COLOR,
    INPUT_EVENT_TYPE: boardModule.INPUT_EVENT_TYPE,
    BORDER_TYPE: boardModule.BORDER_TYPE,
    Markers: markersModule.Markers,
    PromotionDialog: promotionModule.PromotionDialog,
    PROMOTION_DIALOG_RESULT_TYPE: promotionModule.PROMOTION_DIALOG_RESULT_TYPE,
  };
}

function initBoard() {
  const { Chessboard, COLOR, BORDER_TYPE, Markers, PromotionDialog } = state.mods;

  try {
    state.board = new Chessboard(dom.board, {
      position: state.chess.fen(),
      orientation: COLOR.white,
      assetsUrl: CDN.assets,
      style: {
        borderType: BORDER_TYPE.none,
        pieces: { file: "pieces/staunty.svg" },
        animationDuration: 220,
      },
      extensions: [{ class: Markers }, { class: PromotionDialog }],
    });
  } catch (error) {
    console.error(error);
    showBoardFallback("Não foi possível iniciar o tabuleiro. Verifique o console.");
  }
}

async function setBoardPosition(fen, animate = false) {
  if (!state.board) return;
  try {
    await state.board.setPosition(fen, animate);
  } catch (error) {
    console.error("Falha ao atualizar o tabuleiro", error);
  }
}

function isPlayable() {
  return Boolean(state.snapshot && state.snapshot.outcome === "*");
}

function enableBoardInput() {
  if (!state.board || !state.mods || !state.chess) return;

  if (state.actionLock || !isPlayable()) {
    state.board.disableMoveInput();
    return;
  }

  const { COLOR } = state.mods;
  const turn = state.chess.turn() === "w" ? COLOR.white : COLOR.black;
  state.board.enableMoveInput(handleMoveInput, turn);
}

function updateControls() {
  const snapshot = state.snapshot;
  const playable = snapshot?.outcome === "*";
  const busy = state.actionLock;

  dom.hint.disabled = !playable || state.tutorStreaming || busy;
  dom.analyze.disabled = !playable || state.tutorStreaming || busy;
  dom.takeback.disabled = busy || !snapshot?.can_takeback;
  dom.reset.disabled = busy;
  dom.flipBoard.disabled = busy;

  const canSave = Boolean(snapshot && snapshot.moves.length > 0);
  dom.saveGame.disabled = busy || !canSave;
  dom.saveName.disabled = busy || !canSave;
}

function translateMethod(method) {
  const labels = {
    Checkmate: "xeque-mate",
    Resignation: "desistência",
    DrawOffer: "empate acordado",
    Stalemate: "afogamento",
    ThreefoldRepetition: "repetição tripla",
    FivefoldRepetition: "repetição quíntupla",
    FiftyMoveRule: "regra dos 50 lances",
    SeventyFiveMoveRule: "regra dos 75 lances",
    InsufficientMaterial: "material insuficiente",
  };
  return labels[method] || method;
}

function updateGameStatus() {
  const snapshot = state.snapshot;
  if (!snapshot) {
    dom.gameStatus.textContent = "Carregando partida…";
    return;
  }

  if (snapshot.outcome !== "*") {
    const method = snapshot.method ? ` · ${translateMethod(snapshot.method)}` : "";
    dom.gameStatus.textContent = `Partida encerrada ${snapshot.outcome}${method}`;
    return;
  }

  let check = "";
  try {
    if (state.chess.isCheck()) check = " · xeque";
  } catch {
    // posição ainda não carregada
  }

  dom.gameStatus.textContent = snapshot.turn === "white"
    ? `Brancas jogam${check}`
    : `Negras jogam${check}`;
}

function renderHistory() {
  const moves = state.snapshot?.moves || [];
  dom.history.replaceChildren();
  dom.moveCount.textContent = `${moves.length} ${moves.length === 1 ? "lance" : "lances"}`;

  if (moves.length === 0) {
    const empty = document.createElement("p");
    empty.className = "placeholder";
    empty.textContent = "Nenhum lance jogado.";
    dom.history.append(empty);
    return;
  }

  for (let i = 0; i < moves.length; i += 2) {
    const row = document.createElement("div");
    row.className = "history-row";

    const number = document.createElement("span");
    number.className = "history-number";
    number.textContent = `${i / 2 + 1}.`;
    row.append(number);

    for (let j = i; j < Math.min(i + 2, moves.length); j++) {
      const move = document.createElement("span");
      move.className = "history-move";
      if (j === moves.length - 1) move.classList.add("history-move--last");
      move.textContent = moves[j].san;
      row.append(move);
    }

    dom.history.append(row);
  }

  dom.history.scrollTop = dom.history.scrollHeight;
}

function resetTutorPanel(message = "Faça um lance ou peça uma Dica para o tutor analisar a posição.") {
  dom.tutorText.textContent = "";
  dom.tutorPlaceholder.textContent = message;
  dom.tutorPlaceholder.hidden = !message;
  dom.tutorMeta.hidden = true;
  dom.tutorBest.textContent = "—";
  dom.tutorEval.textContent = "—";
  dom.tutorEval.removeAttribute("title");
  dom.tutorPv.textContent = "—";
  dom.tutorCaret.hidden = true;
  setTutorStatus("");
}

function formatScoreForWhite(score, turn) {
  if (!score) return "";
  const sign = turn === "black" ? -1 : 1;

  if (score.type === "mate") {
    const value = score.value * sign;
    return value > 0 ? `M${value}` : `-M${-value}`;
  }
  if (score.type === "cp") {
    const value = score.value * sign;
    return `${value > 0 ? "+" : ""}${(value / 100).toFixed(2)}`;
  }
  return "";
}

function renderTutorMeta(meta) {
  const line = Array.isArray(meta?.lines) && meta.lines.length > 0 ? meta.lines[0] : null;
  const best = meta?.best_move_san || meta?.best_move || "—";

  dom.tutorBest.textContent = best === "—" ? "—" : `Melhor: ${best}`;

  const whiteScore = line?.score ? formatScoreForWhite(line.score, meta?.turn) : "";
  if (whiteScore) {
    dom.tutorEval.textContent = `Avaliação: ${whiteScore}`;
    dom.tutorEval.title = "Perspectiva das brancas";
  } else if (line?.score_text) {
    dom.tutorEval.textContent = `Avaliação: ${line.score_text}`;
    dom.tutorEval.title = "Perspectiva de quem deve jogar";
  } else {
    dom.tutorEval.textContent = "Avaliação: —";
    dom.tutorEval.removeAttribute("title");
  }

  const pv = Array.isArray(line?.pv_san) ? line.pv_san : [];
  dom.tutorPv.textContent = pv.length
    ? `PV: ${pv.slice(0, 10).join(" ")}${pv.length > 10 ? " …" : ""}`
    : "PV: —";

  dom.tutorMeta.hidden = false;
  dom.tutorPlaceholder.hidden = true;
  dom.tutorCaret.hidden = false;
}

function setEval(score, turn) {
  if (!score || (score.type !== "cp" && score.type !== "mate")) {
    setEvalUnknown();
    return;
  }

  const sign = turn === "black" ? -1 : 1;
  const value = score.value * sign;
  let probability;
  let label;

  if (score.type === "mate") {
    probability = value > 0 ? 1 : 0;
    label = value > 0 ? `M${value}` : `-M${-value}`;
  } else {
    probability = 1 / (1 + Math.pow(10, -value / 400));
    probability = Math.max(0.02, Math.min(0.98, probability));
    label = `${value > 0 ? "+" : ""}${(value / 100).toFixed(2)}`;
  }

  dom.evalWhite.style.height = `${probability * 100}%`;
  dom.evalLabel.textContent = label;
  dom.evalBar.title = `Avaliação (brancas): ${label}`;
}

function setEvalUnknown() {
  dom.evalWhite.style.height = "50%";
  dom.evalLabel.textContent = "—";
  dom.evalBar.title = "Avaliação indisponível";
}

function setEvalLoading() {
  dom.evalLabel.textContent = "…";
  dom.evalBar.title = "Calculando avaliação…";
}

function setEvalTerminal(outcome) {
  if (outcome === "1-0") {
    dom.evalWhite.style.height = "100%";
    dom.evalLabel.textContent = "1-0";
  } else if (outcome === "0-1") {
    dom.evalWhite.style.height = "0%";
    dom.evalLabel.textContent = "0-1";
  } else {
    dom.evalWhite.style.height = "50%";
    dom.evalLabel.textContent = "½";
  }
  dom.evalBar.title = "Partida encerrada";
}

function abortEval() {
  if (state.evalController) {
    state.evalController.abort();
    state.evalController = null;
  }
}

async function analyzePosition() {
  if (!state.snapshot) return;

  if (state.snapshot.outcome !== "*") {
    setEvalTerminal(state.snapshot.outcome);
    return;
  }

  abortEval();
  const controller = new AbortController();
  state.evalController = controller;
  const revision = state.snapshot.revision;
  setEvalLoading();

  try {
    const data = await api("/api/analysis", {
      method: "POST",
      body: { multi_pv: 1, move_time_ms: 600 },
      signal: controller.signal,
    });

    if (controller.signal.aborted || !state.snapshot || state.snapshot.revision !== data.revision) {
      return;
    }

    const line = data.lines?.[0];
    if (line) setEval(line.score, data.turn);
    else setEvalUnknown();
  } catch (error) {
    if (error.name === "AbortError") return;
    console.warn("Análise da barra de avaliação falhou:", error);
    setEvalUnknown();
  } finally {
    if (state.evalController === controller) state.evalController = null;
  }
}

async function applySnapshot(snapshot, { tutorMessage } = {}) {
  state.snapshot = snapshot;

  try {
    state.chess.load(snapshot.fen);
  } catch (error) {
    console.error("FEN inválida recebida do servidor", error);
    setBoardMessage("O servidor devolveu uma posição inválida.", true);
  }

  await setBoardPosition(snapshot.fen, true);
  renderHistory();
  updateGameStatus();
  updateControls();
  resetTutorPanel(tutorMessage || "Posição atualizada. Peça uma dica ou análise.");
  enableBoardInput();

  if (snapshot.outcome !== "*") {
    setEvalTerminal(snapshot.outcome);
  } else {
    analyzePosition();
  }
}

function parseSSEBlock(block) {
  let event = "message";
  const data = [];

  for (const rawLine of block.split("\n")) {
    const line = rawLine.endsWith("\r") ? rawLine.slice(0, -1) : rawLine;
    if (line.startsWith("event:")) {
      event = line.slice("event:".length).trim();
    } else if (line.startsWith("data:")) {
      data.push(line.slice("data:".length).trimStart());
    }
  }

  return { event, data: data.join("\n") };
}

function handleTutorEvent({ event, data }) {
  let payload = null;
  if (data) {
    try {
      payload = JSON.parse(data);
    } catch {
      return;
    }
  }

  if (event === "meta") {
    renderTutorMeta(payload);
    setTutorStatus("Stockfish calculou. Recebendo a explicação…");
    const line = payload?.lines?.[0];
    if (line?.score) setEval(line.score, payload.turn);
    return;
  }

  if (event === "token") {
    const text = payload?.text || "";
    if (!text) return;
    dom.tutorPlaceholder.hidden = true;
    dom.tutorCaret.hidden = false;
    dom.tutorText.textContent += text;
    dom.tutorOutput.scrollTop = dom.tutorOutput.scrollHeight;
    return;
  }

  if (event === "done") {
    dom.tutorCaret.hidden = true;
    const chars = Number(payload?.chars || 0);
    setTutorStatus(chars > 0 ? `Concluído · ${chars} caracteres.` : "Concluído.");
    return;
  }

  if (event === "error") {
    dom.tutorCaret.hidden = true;
    dom.tutorPlaceholder.hidden = true;
    setTutorStatus(payload?.error || "Falha ao gerar a explicação.", true);
  }
}

async function consumeTutorSSE(response) {
  const reader = response.body.getReader();
  const decoder = new TextDecoder();
  let buffer = "";
  let terminal = false;

  while (true) {
    const { value, done } = await reader.read();
    if (done) break;

    buffer += decoder.decode(value, { stream: true });

    let boundary;
    while ((boundary = buffer.indexOf("\n\n")) !== -1) {
      const block = buffer.slice(0, boundary);
      buffer = buffer.slice(boundary + 2);
      if (!block.trim()) continue;

      const parsed = parseSSEBlock(block);
      handleTutorEvent(parsed);
      if (parsed.event === "done" || parsed.event === "error") terminal = true;
    }
  }

  buffer += decoder.decode();
  if (buffer.trim()) {
    const parsed = parseSSEBlock(buffer);
    handleTutorEvent(parsed);
    if (parsed.event === "done" || parsed.event === "error") terminal = true;
  }

  return terminal;
}

function cancelTutorStream(message = "") {
  state.tutorStopMessage = message;
  if (state.tutorController) state.tutorController.abort();
}

function setTutorBusy(busy) {
  state.tutorStreaming = busy;
  dom.tutorOutput.setAttribute("aria-busy", busy ? "true" : "false");
  updateControls();
}

async function streamTutor(mode) {
  if (state.tutorStreaming || !isPlayable()) return;

  abortEval();
  resetTutorPanel("Consultando Stockfish e preparando a explicação…");
  setTutorBusy(true);
  state.tutorStopMessage = "";

  const controller = new AbortController();
  state.tutorController = controller;
  const isHint = mode === "hint";
  setTutorStatus(isHint ? "Consultando Stockfish para a dica…" : "Analisando a posição…");

  try {
    const response = await fetch("/api/tutor/stream", {
      method: "POST",
      headers: {
        "Content-Type": "application/json",
        Accept: "text/event-stream",
      },
      body: JSON.stringify({
        mode,
        multi_pv: isHint ? 1 : 3,
        move_time_ms: isHint ? 600 : 1000,
      }),
      signal: controller.signal,
    });

    if (!response.ok) {
      const payload = await response.json().catch(() => null);
      throw new Error(payload?.error || `O tutor respondeu HTTP ${response.status}.`);
    }
    if (!response.body) {
      throw new Error("Streaming não é suportado por este navegador.");
    }

    const terminal = await consumeTutorSSE(response);
    if (!terminal) {
      dom.tutorCaret.hidden = true;
      setTutorStatus("O stream terminou sem evento final.", true);
    }
  } catch (error) {
    dom.tutorCaret.hidden = true;
    if (error.name === "AbortError") {
      const message = state.tutorStopMessage || "Streaming cancelado.";
      setTutorStatus(message, Boolean(state.tutorStopMessage));
    } else {
      setTutorStatus(error.message, true);
    }
  } finally {
    if (state.tutorController === controller) state.tutorController = null;
    setTutorBusy(false);
  }
}

function handleMoveInput(event) {
  const { INPUT_EVENT_TYPE, PROMOTION_DIALOG_RESULT_TYPE, Chess } = state.mods;

  if (!state.snapshot || state.snapshot.outcome !== "*" || state.actionLock) {
    return false;
  }

  switch (event.type) {
    case INPUT_EVENT_TYPE.moveInputStarted: {
      const piece = state.chess.get(event.squareFrom);
      if (!piece || piece.color !== state.chess.turn()) return false;

      const moves = state.chess.moves({ square: event.squareFrom, verbose: true });
      event.chessboard.addLegalMovesMarkers(moves);
      return moves.length > 0;
    }

    case INPUT_EVENT_TYPE.movingOverSquare:
      return;

    case INPUT_EVENT_TYPE.validateMoveInput: {
      event.chessboard.removeLegalMovesMarkers();

      const piece = state.chess.get(event.squareFrom);
      const lastRank = state.chess.turn() === "w" ? "8" : "1";
      if (piece?.type === "p" && event.squareTo.endsWith(lastRank)) {
        const from = event.squareFrom;
        const to = event.squareTo;

        event.chessboard.showPromotionDialog(to, state.chess.turn(), (result) => {
          event.chessboard.setPosition(state.chess.fen(), true);

          if (result.type === PROMOTION_DIALOG_RESULT_TYPE.pieceSelected) {
            const pieceCode = (result.piece || "wq").toLowerCase();
            const promotion = pieceCode.slice(-1);
            submitMove(from, to, promotion);
          } else {
            enableBoardInput();
          }
        });

        return false;
      }

      try {
        const probe = new Chess(state.chess.fen());
        probe.move({ from: event.squareFrom, to: event.squareTo });
        return true;
      } catch {
        return false;
      }
    }

    case INPUT_EVENT_TYPE.moveInputCanceled:
      event.chessboard.removeLegalMovesMarkers();
      event.chessboard.setPosition(state.chess.fen(), true);
      return;

    case INPUT_EVENT_TYPE.moveInputFinished:
      event.chessboard.removeLegalMovesMarkers();
      if (event.legalMove) {
        submitMove(event.squareFrom, event.squareTo);
      }
      return;

    default:
      return;
  }
}

async function submitMove(from, to, promotion) {
  if (state.actionLock || !isPlayable()) return;

  state.actionLock = true;
  cancelTutorStream("Posição alterada; streaming anterior descartado.");
  abortEval();
  setBoardMessage("Aplicando lance…");
  updateControls();
  state.board?.disableMoveInput();

  const uci = `${from}${to}${promotion || ""}`;

  try {
    const snapshot = await api("/api/game/moves", {
      method: "POST",
      body: { move: uci },
    });

    await applySnapshot(snapshot, {
      tutorMessage: "Lance aplicado. Peça uma dica ou uma análise da nova posição.",
    });
    setBoardMessage(`Lance ${snapshot.moves.at(-1)?.san || uci} aplicado.`);
  } catch (error) {
    setBoardMessage(error.message, true);
    if (state.snapshot) {
      state.chess.load(state.snapshot.fen);
      await setBoardPosition(state.snapshot.fen, true);
    }
    await resyncFromServer();
  } finally {
    state.actionLock = false;
    updateControls();
    enableBoardInput();
  }
}

async function resyncFromServer() {
  try {
    const snapshot = await api("/api/game");
    await applySnapshot(snapshot, {
      tutorMessage: "Posição restaurada. Peça uma dica ou análise.",
    });
  } catch (error) {
    console.error("Falha ao ressincronizar a partida", error);
  }
}

async function takeback() {
  if (state.actionLock) return;

  state.actionLock = true;
  cancelTutorStream("Posição alterada; streaming anterior descartado.");
  abortEval();
  updateControls();
  state.board?.disableMoveInput();

  try {
    const snapshot = await api("/api/game/takeback", { method: "POST" });
    await applySnapshot(snapshot, {
      tutorMessage: "Lance desfeito. Peça uma dica ou análise.",
    });
    setBoardMessage("Último lance desfeito.");
  } catch (error) {
    setBoardMessage(error.message, true);
  } finally {
    state.actionLock = false;
    updateControls();
    enableBoardInput();
  }
}

async function resetGame() {
  if (state.actionLock) return;
  if (state.snapshot?.moves.length > 0 && !window.confirm("Reiniciar a partida? Os lances não salvos serão perdidos.")) {
    return;
  }

  state.actionLock = true;
  cancelTutorStream("Partida reiniciada; streaming anterior descartado.");
  abortEval();
  updateControls();
  state.board?.disableMoveInput();

  try {
    const snapshot = await api("/api/game/reset", { method: "POST" });
    await applySnapshot(snapshot, {
      tutorMessage: "Nova partida. Faça um lance ou peça uma dica.",
    });
    setBoardMessage("Nova partida iniciada.");
  } catch (error) {
    setBoardMessage(error.message, true);
  } finally {
    state.actionLock = false;
    updateControls();
    enableBoardInput();
  }
}

async function saveGame() {
  if (state.actionLock || !state.snapshot || state.snapshot.moves.length === 0) return;

  state.actionLock = true;
  updateControls();

  try {
    const payload = await api("/api/games", {
      method: "POST",
      body: { name: dom.saveName.value.trim() },
    });
    dom.saveName.value = "";
    setBoardMessage(`Partida salva como "${payload.game.name}".`);
    await loadSavedGames();
  } catch (error) {
    setBoardMessage(error.message, true);
  } finally {
    state.actionLock = false;
    updateControls();
  }
}

function formatDate(value) {
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return value;
  return date.toLocaleString("pt-BR");
}

function renderSavedGames() {
  dom.savedGames.replaceChildren();

  if (state.games.length === 0) {
    const empty = document.createElement("p");
    empty.className = "placeholder";
    empty.textContent = "Nenhuma partida salva ainda.";
    dom.savedGames.append(empty);
    return;
  }

  for (const game of state.games) {
    const card = document.createElement("article");
    card.className = "saved-game";

    const name = document.createElement("h3");
    name.textContent = game.name;
    card.append(name);

    const meta = document.createElement("p");
    meta.className = "saved-game__meta";
    const outcome = game.outcome === "*" ? "em andamento" : game.outcome;
    meta.textContent = `${formatDate(game.saved_at)} · ${game.move_count} ${
      game.move_count === 1 ? "lance" : "lances"
    } · ${outcome}`;
    card.append(meta);

    const actions = document.createElement("div");
    actions.className = "saved-game__actions";

    const load = document.createElement("button");
    load.className = "button button--small";
    load.type = "button";
    load.textContent = "Carregar";
    load.addEventListener("click", () => loadSavedGame(game.id));
    actions.append(load);

    const remove = document.createElement("button");
    remove.className = "button button--small button--danger";
    remove.type = "button";
    remove.textContent = "Excluir";
    remove.addEventListener("click", () => deleteSavedGame(game));
    actions.append(remove);

    card.append(actions);
    dom.savedGames.append(card);
  }
}

async function loadSavedGames() {
  dom.refreshGames.disabled = true;
  try {
    const payload = await api("/api/games");
    state.games = payload?.games || [];
    renderSavedGames();
  } catch (error) {
    dom.savedGames.replaceChildren();
    const empty = document.createElement("p");
    empty.className = "placeholder";
    empty.textContent = `Falha ao carregar partidas salvas: ${error.message}`;
    dom.savedGames.append(empty);
  } finally {
    dom.refreshGames.disabled = false;
  }
}

async function loadSavedGame(id) {
  if (state.actionLock) return;

  state.actionLock = true;
  cancelTutorStream("Partida carregada; streaming anterior descartado.");
  abortEval();
  updateControls();
  state.board?.disableMoveInput();

  try {
    const snapshot = await api(`/api/games/${encodeURIComponent(id)}/load`, { method: "POST" });
    await applySnapshot(snapshot, {
      tutorMessage: "Partida carregada. Peça uma dica ou análise.",
    });
    setBoardMessage("Partida carregada.");
  } catch (error) {
    setBoardMessage(error.message, true);
  } finally {
    state.actionLock = false;
    updateControls();
    enableBoardInput();
  }
}

async function deleteSavedGame(game) {
  if (!window.confirm(`Excluir a partida "${game.name}"?`)) return;

  try {
    await api(`/api/games/${encodeURIComponent(game.id)}`, { method: "DELETE" });
    setBoardMessage(`Partida "${game.name}" excluída.`);
    await loadSavedGames();
  } catch (error) {
    setBoardMessage(error.message, true);
  }
}

function flipBoard() {
  if (!state.board) return;
  const { COLOR } = state.mods;
  state.orientation = state.orientation === "white" ? "black" : "white";
  state.board.setOrientation(state.orientation === "white" ? COLOR.white : COLOR.black);
}

async function checkHealth() {
  setEngineState("pending", "Verificando Stockfish…");
  try {
    const payload = await api("/api/health");
    const name = payload?.engine?.name || "Stockfish";
    setEngineState("ok", `${name} · online`);
    dom.engineChip.title = `${payload.engine.path} · ${payload.engine.latency_ms} ms`;
  } catch (error) {
    setEngineState("error", "Stockfish offline");
    dom.engineChip.title = error.message;
  }
}

async function loadCurrentGame(options = {}) {
  try {
    const snapshot = await api("/api/game");
    await applySnapshot(snapshot, {
      tutorMessage: options.tutorMessage || "Faça um lance ou peça uma Dica para o tutor analisar a posição.",
    });
    setBoardMessage("Partida pronta.");
  } catch (error) {
    setBoardMessage(error.message, true);
  }
}

function bindEvents() {
  dom.hint.addEventListener("click", () => streamTutor("hint"));
  dom.analyze.addEventListener("click", () => streamTutor("analysis"));
  dom.takeback.addEventListener("click", takeback);
  dom.reset.addEventListener("click", resetGame);
  dom.flipBoard.addEventListener("click", flipBoard);
  dom.saveGame.addEventListener("click", saveGame);
  dom.refreshGames.addEventListener("click", loadSavedGames);
  dom.saveName.addEventListener("keydown", (event) => {
    if (event.key === "Enter") saveGame();
  });
}

async function init() {
  try {
    state.mods = await loadLibraries();
  } catch (error) {
    console.error(error);
    showBoardFallback("Falha ao carregar cm-chessboard/chess.js pelo CDN. Verifique a conexão.");
    return;
  }

  state.chess = new state.mods.Chess();
  initBoard();
  bindEvents();

  await Promise.allSettled([checkHealth(), loadCurrentGame(), loadSavedGames()]);
  window.setInterval(checkHealth, 60000);
  window.__chessTutorReady = true;
}

init().catch((error) => {
  console.error(error);
  setBoardMessage(`Falha ao iniciar a aplicação: ${error.message}`, true);
});
