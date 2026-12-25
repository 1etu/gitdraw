(async () => {
    let info;
    try {
        info = await window.go.main.App.CheckUpdate();
    } catch (e) {
        return; // offline: stay quiet
    }
    if (!info.available) return;

    const bar = document.createElement('div');
    bar.style.cssText = 'position:fixed;right:16px;bottom:16px;z-index:9999;padding:12px 16px;' +
        'background:#161b22;color:#e6edf3;border:1px solid #30363d;border-radius:8px;';
    const text = document.createElement('span');
    text.textContent = 'New version ' + info.latest + ' available ';
    const update = document.createElement('button');
    update.textContent = 'Update now';
    const later = document.createElement('button');
    later.textContent = 'Later';
    later.onclick = () => bar.remove();

    update.onclick = async () => {
        update.disabled = later.disabled = true;
        text.textContent = 'Updating… the app will restart ';
        try {
            await window.go.main.App.InstallUpdate();
        } catch (e) {
            text.textContent = 'Update failed: ' + e + ' ';
            update.disabled = later.disabled = false;
        }
    };

    bar.append(text, update, ' ', later);
    document.body.appendChild(bar);
})();
