/* GitDraw AI Studio: AI drawing, AI commit messages, file/folder targets and a
 * history-preserving Generate button. Injected by gui_ai.go after the page has
 * loaded; it relies on the globals of gui/index.html (state, els, $, $$,
 * clearGraph, updateCount, showToast, saveHistory). */
(function () {
    'use strict';

    const App = () => window.go.main.App;

    const PRESETS = {
        gemini:     { baseUrl: 'https://generativelanguage.googleapis.com/v1beta/openai', model: 'gemini-2.5-flash' },
        groq:       { baseUrl: 'https://api.groq.com/openai/v1', model: 'llama-3.3-70b-versatile' },
        openrouter: { baseUrl: 'https://openrouter.ai/api/v1', model: 'meta-llama/llama-3.3-70b-instruct:free' },
        ollama:     { baseUrl: 'http://localhost:11434/v1', model: 'llama3.1' },
        custom:     { baseUrl: '', model: '' }
    };
    const STYLES = [
        'Clean conventional commits (feat:, fix:, docs:)',
        'Short, lowercase, to the point',
        'Funny developer humour',
        'Poetic and a little dramatic',
        'Changelog style: Added / Fixed / Improved',
        'Gitmoji: start with a fitting emoji'
    ];
    const EDITABLE_EXT = ['.md', '.markdown', '.rst', '.log'];

    const targets = new Set();
    let repoFiles = [];

    function el(tag, attrs, children) {
        const e = document.createElement(tag);
        Object.entries(attrs || {}).forEach(([k, v]) => {
            if (k === 'class') e.className = v;
            else if (k === 'text') e.textContent = v;
            else if (k.startsWith('on')) e.addEventListener(k.slice(2), v);
            else e.setAttribute(k, v);
        });
        (children || []).forEach(c => e.appendChild(c));
        return e;
    }

    function card(title, bodyChildren) {
        return el('div', { class: 'settings-card' }, [
            el('div', { class: 'card-header' }, [el('h3', { text: title })]),
            el('div', { class: 'card-body' }, bodyChildren)
        ]);
    }

    function group(label, input, hint) {
        const g = el('div', { class: 'form-group' }, [el('label', { text: label }), input]);
        if (hint) g.appendChild(el('p', { class: 'form-hint', text: hint }));
        return g;
    }

    function setStatus(node, text, kind) {
        node.textContent = text || '';
        node.className = 'ai-status' + (kind ? ' ' + kind : '');
    }

    const isError = res => typeof res === 'string' && res.startsWith('error:');
    const errText = res => res.replace(/^error:\s*/, '');

    // ------------------------------------------------------------ provider
    const ui = {};

    ui.preset = el('select', { class: 'select' }, [
        el('option', { value: 'gemini', text: 'Google Gemini (free tier)' }),
        el('option', { value: 'groq', text: 'Groq (free tier)' }),
        el('option', { value: 'openrouter', text: 'OpenRouter (free models)' }),
        el('option', { value: 'ollama', text: 'Ollama (local, no key)' }),
        el('option', { value: 'custom', text: 'Other OpenAI-compatible' })
    ]);
    ui.baseUrl = el('input', { class: 'input', type: 'text', spellcheck: 'false' });
    ui.model = el('input', { class: 'input', type: 'text', spellcheck: 'false' });
    ui.apiKey = el('input', { class: 'input', type: 'password', spellcheck: 'false', autocomplete: 'off', placeholder: 'paste your API key' });
    ui.remember = el('input', { type: 'checkbox' });
    ui.providerStatus = el('div', { class: 'ai-status' });

    function getCfg() {
        return { baseUrl: ui.baseUrl.value.trim(), model: ui.model.value.trim(), apiKey: ui.apiKey.value.trim() };
    }

    ui.preset.addEventListener('change', () => {
        const p = PRESETS[ui.preset.value];
        if (ui.preset.value !== 'custom') {
            ui.baseUrl.value = p.baseUrl;
            ui.model.value = p.model;
        }
    });

    async function saveSettings() {
        const cfg = getCfg();
        const res = await App().SaveAISettings(JSON.stringify({
            baseUrl: cfg.baseUrl, model: cfg.model, apiKey: cfg.apiKey, remember: ui.remember.checked
        }));
        if (isError(res)) setStatus(ui.providerStatus, errText(res), 'error');
        else setStatus(ui.providerStatus, ui.remember.checked
            ? 'Saved. The key is stored on this computer in your user profile (plain text file).'
            : 'Saved (the key is kept only while the app is open).', 'ok');
    }

    const providerCard = card('AI provider', [
        el('div', { class: 'ai-grid' }, [
            group('Provider', ui.preset),
            group('Model', ui.model, 'Model names change - copy a current free one from your provider.')
        ]),
        group('Base URL', ui.baseUrl),
        group('API key', ui.apiKey, 'Sent only to the provider above. Never written into commits.'),
        el('label', { class: 'checkbox' }, [ui.remember, el('span', { class: 'checkbox-mark' }), el('span', { text: 'Remember the key on this computer' })]),
        el('div', { class: 'ai-row', style: 'margin-top:10px' }, [
            el('button', { class: 'btn btn-sm', text: 'Save settings', onclick: saveSettings })
        ]),
        ui.providerStatus
    ]);

    // --------------------------------------------------------------- art
    ui.artPrompt = el('textarea', { class: 'input', placeholder: 'e.g. a mountain range with a rising sun / a heart / a wave pattern / my name in bold letters' });
    ui.artFeedback = el('input', { class: 'input', type: 'text', placeholder: 'Refine: "make it bigger", "add stars", "thinner lines"' });
    ui.artStatus = el('div', { class: 'ai-status' });
    ui.drawBtn = el('button', { class: 'btn btn-primary btn-sm', text: 'Draw with AI' });
    ui.refineBtn = el('button', { class: 'btn btn-sm', text: 'Refine' });

    function currentRows() {
        const rows = [];
        for (let day = 0; day < 7; day++) {
            let r = '';
            for (let week = 0; week < 53; week++) r += String(state.cells.get(`${week}-${day}`) || 0);
            rows.push(r);
        }
        return rows;
    }

    function applyArt(cells) {
        saveHistory();
        clearGraph();
        cells.forEach(c => {
            state.cells.set(`${c.week}-${c.day}`, c.level);
            const cell = document.querySelector(`.cell[data-week="${c.week}"][data-day="${c.day}"]`);
            if (cell) cell.dataset.level = String(c.level);
        });
        updateCount();
    }

    async function drawWithAI(refine) {
        const prompt = ui.artPrompt.value.trim();
        if (!prompt) { setStatus(ui.artStatus, 'Describe what the AI should draw first.', 'error'); return; }
        const refining = refine && state.cells.size > 0;
        ui.drawBtn.disabled = ui.refineBtn.disabled = true;
        setStatus(ui.artStatus, refining ? 'Refining...' : 'Drawing... (free models can take 10-30 seconds)');
        try {
            const res = await App().AIDrawArt(
                JSON.stringify(getCfg()), prompt,
                refining ? ui.artFeedback.value.trim() : '',
                refining ? JSON.stringify(currentRows()) : ''
            );
            if (isError(res)) { setStatus(ui.artStatus, errText(res), 'error'); return; }
            applyArt(JSON.parse(res).cells);
            setStatus(ui.artStatus, 'Done. Tweak it by hand, or describe a change and press Refine (Undo works too).', 'ok');
        } catch (e) {
            setStatus(ui.artStatus, 'Something went wrong: ' + e, 'error');
        } finally {
            ui.drawBtn.disabled = ui.refineBtn.disabled = false;
        }
    }
    ui.drawBtn.addEventListener('click', () => drawWithAI(false));
    ui.refineBtn.addEventListener('click', () => drawWithAI(true));

    const artCard = card('Draw with AI', [
        group('What should it draw?', ui.artPrompt, 'The graph is only 7 pixels tall, so simple bold shapes, patterns and short words work best.'),
        el('div', { class: 'ai-row' }, [ui.drawBtn]),
        el('div', { class: 'ai-row', style: 'margin-top:8px' }, [ui.artFeedback, ui.refineBtn]),
        ui.artStatus
    ]);

    // ---------------------------------------------------------- messages
    ui.useMsgs = el('input', { type: 'checkbox' });
    ui.bio = el('textarea', { class: 'input', placeholder: 'A few words about you and the art, e.g. "Backend dev, loves space. This art is a rocket launching."' });
    ui.style = el('input', { class: 'input', type: 'text', placeholder: 'What kind of messages? e.g. conventional commits, funny, poetic...' });
    ui.msgs = el('textarea', { class: 'input ai-msgs', placeholder: 'Press "Preview messages" to see them here. You can edit or delete lines - one message per line.' });
    ui.msgStatus = el('div', { class: 'ai-status' });
    ui.msgBtn = el('button', { class: 'btn btn-sm', text: 'Preview messages' });

    const styleChips = el('div', { class: 'ai-chips' }, STYLES.map(s =>
        el('span', { class: 'ai-chip', text: s.split(':')[0].split(' (')[0], title: s, onclick: () => { ui.style.value = s; } })));

    ui.msgBtn.addEventListener('click', async () => {
        ui.msgBtn.disabled = true;
        setStatus(ui.msgStatus, 'Writing messages...');
        try {
            const total = parseInt(els.commitCount.textContent.replace(/,/g, '')) || 40;
            const res = await App().AIPreviewMessages(
                JSON.stringify(getCfg()), ui.bio.value, ui.style.value, ui.artPrompt.value, Math.min(Math.max(total, 10), 100));
            if (isError(res)) { setStatus(ui.msgStatus, errText(res), 'error'); return; }
            const list = JSON.parse(res);
            ui.msgs.value = list.join('\n');
            ui.useMsgs.checked = true;
            setStatus(ui.msgStatus, `${list.length} messages ready. They are shuffled across your commits; edit freely.`, 'ok');
        } catch (e) {
            setStatus(ui.msgStatus, 'Something went wrong: ' + e, 'error');
        } finally {
            ui.msgBtn.disabled = false;
        }
    });

    const msgCard = card('AI commit messages', [
        el('label', { class: 'checkbox' }, [ui.useMsgs, el('span', { class: 'checkbox-mark' }), el('span', { text: 'Use AI-written commit messages' })]),
        group('About you / your art', ui.bio),
        group('Message style', ui.style),
        styleChips,
        el('div', { class: 'ai-row', style: 'margin-top:10px' }, [ui.msgBtn]),
        group('Messages (one per line)', ui.msgs),
        ui.msgStatus
    ]);

    // ----------------------------------------------------------- targets
    ui.filter = el('input', { class: 'input', type: 'text', placeholder: 'Filter files...' });
    ui.fileList = el('div', { class: 'ai-files' });
    ui.chips = el('div', { class: 'ai-chips' });
    ui.manual = el('input', { class: 'input', type: 'text', placeholder: 'or type a path: docs/notes.md  or  src/' });
    ui.fileStatus = el('div', { class: 'ai-status' });

    function renderChips() {
        ui.chips.textContent = '';
        if (targets.size === 0) {
            ui.chips.appendChild(el('span', { class: 'form-hint', text: 'Nothing selected: commits go into a new file called gitdraw.txt.' }));
            return;
        }
        targets.forEach(t => ui.chips.appendChild(el('span', { class: 'ai-chip selected' }, [
            el('span', { text: t }),
            el('button', { title: 'Remove', text: '\u00d7', onclick: () => { targets.delete(t); renderChips(); renderFiles(); } })
        ])));
    }

    function isEditable(path) {
        const lower = path.toLowerCase();
        return lower.endsWith('/gitdraw.txt') || lower === 'gitdraw.txt' || EDITABLE_EXT.some(e => lower.endsWith(e));
    }

    function renderFiles() {
        const q = ui.filter.value.trim().toLowerCase();
        const dirs = new Set();
        repoFiles.forEach(f => {
            const parts = f.split('/');
            for (let i = 1; i < parts.length; i++) dirs.add(parts.slice(0, i).join('/') + '/');
        });
        const items = [...[...dirs].sort().map(d => ({ path: d, dir: true })), ...repoFiles.map(f => ({ path: f, dir: false }))]
            .filter(i => !q || i.path.toLowerCase().includes(q));
        ui.fileList.textContent = '';
        if (items.length === 0) {
            ui.fileList.appendChild(el('div', { class: 'form-hint', text: repoFiles.length ? 'No match.' : 'Press "Load repository files".' }));
            return;
        }
        items.slice(0, 400).forEach(i => {
            const ok = i.dir || isEditable(i.path);
            const cb = el('input', { type: 'checkbox' });
            cb.checked = targets.has(i.path);
            cb.disabled = !ok;
            cb.addEventListener('change', () => {
                if (cb.checked) targets.add(i.path); else targets.delete(i.path);
                renderChips();
            });
            ui.fileList.appendChild(el('label', {
                class: 'ai-file' + (ok ? '' : ' disabled'),
                title: ok ? '' : 'Only .md, .rst and .log files can be edited safely - select its folder instead.'
            }, [cb, el('span', { class: 'name' + (i.dir ? ' dir' : ''), text: i.path })]));
        });
        if (items.length > 400) ui.fileList.appendChild(el('div', { class: 'form-hint', text: 'Showing the first 400 - use the filter.' }));
    }

    ui.filter.addEventListener('input', renderFiles);
    ui.manual.addEventListener('keydown', e => {
        if (e.key !== 'Enter') return;
        const v = ui.manual.value.trim();
        if (v) { targets.add(v); ui.manual.value = ''; renderChips(); renderFiles(); }
    });

    async function loadFiles() {
        const url = els.remoteUrlInput.value.trim();
        if (!url) { setStatus(ui.fileStatus, 'Enter the repository URL above first.', 'error'); return; }
        setStatus(ui.fileStatus, 'Loading...');
        const res = await App().ListRepoFiles(url);
        if (isError(res)) { setStatus(ui.fileStatus, errText(res), 'error'); return; }
        const info = JSON.parse(res);
        repoFiles = info.files || [];
        renderFiles();
        setStatus(ui.fileStatus, info.empty
            ? 'The repository is empty - commits will go into gitdraw.txt (or a path you type).'
            : `${repoFiles.length} files on branch ${info.branch}. Existing history is kept.`, 'ok');
    }

    const targetCard = card('Files & folders to update', [
        el('p', { class: 'form-hint', text: 'Each commit touches one selected item in turn. Files get one tiny marker line at the end (.md, .rst, .log). Select a folder to add a hidden .gitdraw file there - safe for code folders.' }),
        el('div', { class: 'ai-row', style: 'margin-top:8px' }, [
            el('button', { class: 'btn btn-sm', text: 'Load repository files', onclick: loadFiles }), ui.filter
        ]),
        ui.fileList, ui.chips,
        el('div', { class: 'ai-row', style: 'margin-top:8px' }, [ui.manual]),
        ui.fileStatus
    ]);

    // ---------------------------------------------------------- generate
    function buildRequest() {
        const points = Array.from(state.cells.entries()).map(([key, level]) => {
            const [week, day] = key.split('-').map(Number);
            return { week, day, level };
        });
        const useAI = ui.useMsgs.checked;
        const reviewed = useAI ? ui.msgs.value.split('\n').map(s => s.trim()).filter(Boolean) : [];
        return {
            points,
            year: parseInt(els.yearSelect.value),
            intensity: parseInt(els.intensitySlider.value),
            fillBg: els.fillBgCheckbox.checked,
            remoteUrl: els.remoteUrlInput.value.trim(),
            targets: [...targets],
            useAI,
            ai: getCfg(),
            bio: ui.bio.value,
            style: ui.style.value,
            artNote: ui.artPrompt.value,
            messages: reviewed
        };
    }

    let confirmTimer = null;
    const oldBtn = els.generateBtn;
    const genBtn = oldBtn.cloneNode(true); // drops the original click handler
    oldBtn.replaceWith(genBtn);
    els.generateBtn = genBtn;
    const genLabel = genBtn.innerHTML;

    function resetGenerate() {
        clearTimeout(confirmTimer);
        confirmTimer = null;
        genBtn.classList.remove('confirming');
        genBtn.disabled = false;
        genBtn.innerHTML = genLabel;
    }

    genBtn.addEventListener('click', async () => {
        if (state.cells.size === 0) { showToast('Draw something on the graph first!', 'error'); return; }
        const url = els.remoteUrlInput.value.trim();
        if (!url) { showToast('Enter the repository URL first', 'error'); return; }

        if (!confirmTimer) {
            genBtn.classList.add('confirming');
            genBtn.textContent = `Click again to add ${els.commitCount.textContent} commits to ${url}`;
            confirmTimer = setTimeout(resetGenerate, 6000);
            return;
        }
        clearTimeout(confirmTimer);
        genBtn.classList.remove('confirming');
        genBtn.disabled = true;
        genBtn.innerHTML = '<span class="spinner"></span> Generating and pushing...';
        try {
            const res = await App().GenerateStudio(JSON.stringify(buildRequest()));
            if (isError(res)) showToast(errText(res), 'error');
            else {
                const r = JSON.parse(res);
                showToast(`\u2713 Added ${r.commits} commits to ${r.branch}. Existing history was kept.`, 'success');
            }
        } catch (e) {
            showToast('An unexpected error occurred', 'error');
        }
        confirmTimer = null;
        resetGenerate();
    });

    // -------------------------------------------------------------- mount
    const studio = el('div', { class: 'ai-studio' }, [artCard, msgCard, targetCard, providerCard]);
    const anchor = document.querySelector('.auth-notice') || document.querySelector('.action-area');
    anchor.parentNode.insertBefore(studio, anchor);
    renderChips();
    renderFiles();

    (async function init() {
        ui.preset.value = 'gemini';
        ui.baseUrl.value = PRESETS.gemini.baseUrl;
        ui.model.value = PRESETS.gemini.model;
        try {
            const s = JSON.parse(await App().LoadAISettings());
            if (s && s.baseUrl) {
                ui.baseUrl.value = s.baseUrl;
                ui.model.value = s.model || '';
                ui.apiKey.value = s.apiKey || '';
                ui.remember.checked = !!s.remember;
                const match = Object.keys(PRESETS).find(k => PRESETS[k].baseUrl === s.baseUrl);
                ui.preset.value = match || 'custom';
            }
        } catch (e) { /* first run: keep defaults */ }
    })();
})();
