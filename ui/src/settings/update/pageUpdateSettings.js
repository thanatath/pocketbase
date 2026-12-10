import { settingsSidebar } from "../settingsSidebar";

const RESTART_TIMEOUT = 90_000;

export function pageUpdateSettings(route) {
    app.store.title = "Updates";

    const data = store({
        busyText: "", // not empty while updating
    });

    async function load(refresh = false) {
        try {
            app.store.update = await app.pb.send("/api/update", {
                method: "GET",
                query: refresh ? { refresh: 1 } : {},
                requestKey: "updateCheck",
            });
        } catch (err) {
            if (!err.isAbort) {
                app.checkApiError(err);
            }
        }
    }

    async function run(path, body, text) {
        if (data.busyText) {
            return;
        }

        const startedAt = app.store.update.startedAt;
        data.busyText = text;

        try {
            await app.pb.send(path, { method: "POST", body, requestKey: null });
        } catch (err) {
            data.busyText = "";
            app.checkApiError(err);
            return;
        }

        data.busyText = "Restarting...";

        for (let start = Date.now(); Date.now() - start < RESTART_TIMEOUT;) {
            await new Promise((r) => setTimeout(r, 500));
            try {
                const result = await app.pb.send("/api/update", { method: "GET", requestKey: null });
                if (result.startedAt != startedAt) {
                    window.location.reload(); // the UI could have changed too
                    return;
                }
            } catch {
                // still restarting
            }
        }

        data.busyText = "";
        app.toasts.error("PocketBase is taking too long to restart. Check the server.");
    }

    function update() {
        const version = app.store.update.latest.version;
        app.modals.confirm(
            `Do you really want to update to ${version}? PocketBase will restart and the requests will wait for a few seconds.`,
            () => {
                run("/api/update", { version }, "Downloading and checking...");
            },
            null,
            { yesButton: "Update" },
        );
    }

    function rollback() {
        app.modals.confirm(
            `Do you really want to go back to ${app.store.update.previous}? Only the program is changed, your data remains as it is now.`,
            () => {
                run("/api/update/rollback", {}, "Going back...");
            },
            null,
            { yesButton: "Go back" },
        );
    }

    function alert(type, text) {
        return t.div({ className: `alert ${type} m-b-sm`, role: "status" }, t.div({ className: "content" }, text));
    }

    function content() {
        const info = app.store.update;
        const latest = info.latest;

        return [
            t.div(
                { className: "flex gap-10 m-b-sm" },
                t.div({ className: "txt-lg" }, "PocketBase version"),
                app.components.refreshButton({
                    className: "btn sm transparent secondary circle",
                    onclick: () => load(true),
                }),
            ),

            info.error && alert("danger", info.error),
            info.checkError && alert("warning", info.checkError),
            info.problem && alert("warning", "Cannot update. " + info.problem),
            info.docker && alert(
                "warning",
                "PocketBase runs in a container. The update is lost when the container is recreated, unless the PocketBase file is in a volume.",
            ),

            t.div(
                { className: "list" },
                t.div(
                    { className: "list-item" },
                    t.div(
                        { className: "content" },
                        t.span({ className: "txt-hint", style: "min-width: 130px" }, "Installed"),
                        t.strong(null, /^\d/.test(info.currentVersion) ? info.currentVersion : "Local build"),
                        !info.hasUpdate && latest ? t.span({ className: "label success" }, "Up to date") : null,
                    ),
                    info.previous
                        ? t.nav(
                            { className: "actions" },
                            t.button(
                                {
                                    type: "button",
                                    className: "btn sm secondary",
                                    disabled: () => !!data.busyText || !!info.problem,
                                    onclick: rollback,
                                },
                                t.i({ className: "ri-arrow-go-back-line", ariaHidden: true }),
                                t.span(
                                    { className: "txt" },
                                    `Go back to ${/^\d/.test(info.previous) ? info.previous : "local build"}`,
                                ),
                            ),
                        )
                        : null,
                ),
                t.div(
                    { className: "list-item" },
                    t.div(
                        { className: "content" },
                        t.span({ className: "txt-hint", style: "min-width: 130px" }, "Latest"),
                        latest ? t.strong(null, latest.version) : t.span({ className: "txt-hint" }, "No releases yet"),
                        info.hasUpdate ? t.span({ className: "label info" }, "New") : null,
                        latest
                            ? t.small({ className: "txt-hint" }, app.utils.toLocalDatetime(latest.published).slice(0, 16))
                            : null,
                    ),
                    info.hasUpdate
                        ? t.nav(
                            { className: "actions" },
                            t.button(
                                {
                                    type: "button",
                                    className: () => `btn sm ${data.busyText ? "loading" : ""}`,
                                    disabled: () => !!data.busyText || !!info.problem,
                                    onclick: update,
                                },
                                t.i({ className: "ri-download-2-line", ariaHidden: true }),
                                t.span({ className: "txt" }, "Update"),
                            ),
                        )
                        : null,
                ),
            ),

            t.p({
                className: "txt-hint m-t-sm",
                role: "status",
                hidden: () => !data.busyText,
                textContent: () => data.busyText,
            }),

            latest && [
                t.div(
                    { className: "flex gap-10 m-t-base m-b-sm" },
                    t.div({ className: "txt-lg" }, "What's new"),
                    t.a(
                        {
                            href: latest.url,
                            target: "_blank",
                            rel: "noopener noreferrer",
                            className: "link-primary txt-sm",
                        },
                        "View on GitHub",
                    ),
                ),
                t.div(
                    { className: "txt-hint", style: "white-space: pre-wrap; overflow-wrap: anywhere" },
                    latest.notes || "No release notes.",
                ),
            ],
        ].flat().filter(Boolean);
    }

    return t.div(
        { pbEvent: "pageUpdateSettings", className: "page", onmount: () => load() },
        settingsSidebar(),
        t.div(
            { className: "page-content full-height" },
            t.header(
                { className: "page-header" },
                t.nav(
                    { className: "breadcrumbs" },
                    t.div({ className: "breadcrumb-item" }, "Settings"),
                    t.div({ className: "breadcrumb-item" }, () => app.store.title),
                ),
            ),
            t.div(
                { className: "wrapper m-b-base" },
                () => app.store.update ? content() : t.div({ className: "skeleton-loader" }),
            ),
            t.footer({ className: "page-footer" }, app.components.credits()),
        ),
    );
}
