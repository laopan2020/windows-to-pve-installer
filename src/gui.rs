//! egui GUI：按 Go 版 v1.1.4 对齐（760x948，标签在上、控件全宽两列）。
//! GUI 只投递 Action，core 接线在 main.rs。

use eframe::egui::{
    self, Align, Align2, Area, Button, Color32, ComboBox, CornerRadius, CursorIcon, FontData,
    FontDefinitions, FontFamily, Frame, Label, Layout, Margin, Order, ResizeDirection, RichText,
    ScrollArea, Sense, Shadow, Stroke, TextEdit, TextureHandle, TextureOptions, ViewportCommand,
};
use std::sync::Arc;

pub const VERSION: &str = env!("CARGO_PKG_VERSION");
pub const GITHUB_URL: &str = "https://github.com/laopan2020/windows-to-pve-installer";
pub const ANSWER_DOC_URL: &str = "https://pve.proxmox.com/wiki/Automated_Installation";
pub const AUTOPVE_URL: &str = "https://github.com/natankeddem/autopve";

const TITLEBAR_BG: Color32 = Color32::from_rgb(0x23, 0x27, 0x2E);
const ORANGE: Color32 = Color32::from_rgb(0xE5, 0x70, 0x00);
const PAGE_BG: Color32 = Color32::from_rgb(0xEE, 0xF0, 0xF3);
const CARD_BORDER: Color32 = Color32::from_rgb(0xDF, 0xE3, 0xE9);
const INPUT_BORDER: Color32 = Color32::from_rgb(0xC9, 0xCF, 0xD8);
const TEXT_MAIN: Color32 = Color32::from_rgb(0x23, 0x27, 0x2E);
const TEXT_MUTED: Color32 = Color32::from_rgb(0x5A, 0x62, 0x70);
const DANGER: Color32 = Color32::from_rgb(0xC0, 0x39, 0x2B);
const LOG_BG: Color32 = Color32::from_rgb(0x1B, 0x1E, 0x24);
const LOG_TEXT: Color32 = Color32::from_rgb(0xC8, 0xD0, 0xDC);
const LINK: Color32 = Color32::from_rgb(0x17, 0x69, 0xAA);
const TITLEBAR_H: f32 = 60.0;
const DIALOG_W: f32 = 680.0;
/// 自定义配置弹窗固定高（同 Go 版 advView maxH=620），编辑框填满剩余高。
const CUSTOM_DIALOG_H: f32 = 620.0;
/// 首次开机脚本编辑框固定高（同 Go 版 120），内容长框内滚动。
const SCRIPT_EDITOR_H: f32 = 120.0;

/// 窗口/任务栏图标：与 exe 嵌入的 icon.ico、标题栏图标同一张 icon.png
/// （128x128 RGBA 原始像素，由 assets/icon.png 缩放生成，避免引入图片解码依赖）。
pub fn app_icon() -> Arc<egui::IconData> {
    Arc::new(egui::IconData {
        rgba: include_bytes!("../assets/icon-128.rgba").to_vec(),
        width: 128,
        height: 128,
    })
}

pub const ARCH_OPTIONS: [&str; 2] = ["x86_64（本机安装/导出）", "arm64（仅导出 ISO）"];
pub const MIRROR_OPTIONS: [&str; 3] = [
    "官方 download.proxmox.com",
    "清华 mirrors.tuna.tsinghua.edu.cn",
    "中科大 mirrors.ustc.edu.cn",
];
pub const ORDERING_OPTIONS: [&str; 3] = [
    "完全启动后 fully-up（默认）",
    "网络通后 network-online",
    "网络起来前 before-network",
];
pub const ORDERING_VALUES: [&str; 3] = ["fully-up", "network-online", "before-network"];

#[derive(Clone, Copy, PartialEq, Eq, Debug)]
pub enum BootMode {
    Auto,
    Uefi,
    Bios,
}
impl BootMode {
    pub const ALL: [Self; 3] = [Self::Auto, Self::Uefi, Self::Bios];
    pub fn label(self) -> &'static str {
        match self {
            Self::Auto => "自动检测：UEFI",
            Self::Uefi => "UEFI",
            Self::Bios => "BIOS / Legacy",
        }
    }
}

#[derive(Clone, Copy, PartialEq, Eq, Debug)]
pub enum NetworkMode {
    Dhcp,
    Static,
}
impl NetworkMode {
    pub const ALL: [Self; 2] = [Self::Dhcp, Self::Static];
    pub fn label(self) -> &'static str {
        match self {
            Self::Dhcp => "DHCP 自动",
            Self::Static => "静态 IP",
        }
    }
}

#[derive(Clone, Copy, PartialEq, Eq, Debug)]
pub enum IsoSource {
    Online,
    Local,
    CustomUrl,
}
impl IsoSource {
    pub const ALL: [Self; 3] = [Self::Online, Self::Local, Self::CustomUrl];
    pub fn label(self) -> &'static str {
        match self {
            Self::Online => "在线下载",
            Self::Local => "本地 ISO 文件",
            Self::CustomUrl => "自定义链接",
        }
    }
}

#[derive(Clone, Copy, PartialEq, Eq, Debug)]
pub enum AnswerFetch {
    EmbeddedIso,
    Http,
    Partition,
}
impl AnswerFetch {
    pub const ALL: [Self; 3] = [Self::EmbeddedIso, Self::Http, Self::Partition];
    pub fn label(self) -> &'static str {
        match self {
            Self::EmbeddedIso => "ISO 内嵌（默认）",
            Self::Http => "HTTP 网络获取",
            Self::Partition => "独立分区获取",
        }
    }
}

#[derive(Clone, Copy, PartialEq, Eq, Debug)]
pub enum FirstBootScript {
    None,
    Embedded,
    Http,
}
impl FirstBootScript {
    pub const ALL: [Self; 3] = [Self::None, Self::Embedded, Self::Http];
    pub fn label(self) -> &'static str {
        match self {
            Self::None => "不启用",
            Self::Embedded => "粘贴/选择文件（注入 ISO）",
            Self::Http => "脚本 URL（from-url）",
        }
    }
}

#[derive(Clone, Copy, PartialEq, Eq, Debug)]
pub enum Action {
    StartInstall,
    RebootNow,
    ExportIso,
    ExportAnswer,
    CheckUpdate,
    BrowseLocalIso,
    BrowseFirstBootFile,
}

#[derive(Clone, Copy, PartialEq, Eq, Debug)]
enum ConfirmKind {
    StartInstall,
    RebootNow,
}

pub struct App {
    pub boot_mode: BootMode,
    pub boot_detected_label: String,
    pub hostname: String,
    pub root_password: String,
    pub root_password_confirm: String,
    pub network_mode: NetworkMode,
    pub static_ip: String,
    pub static_prefix: String,
    pub static_gateway: String,
    pub static_dns: String,
    pub nics: Vec<String>,
    pub selected_nic: usize,
    pub disks: Vec<String>,
    pub selected_disk: usize,
    pub manual_disk: bool,
    pub manual_disk_name: String,
    pub iso_source: IsoSource,
    pub local_iso_path: String,
    pub custom_iso_url: String,
    pub arch_index: usize,
    pub pve_version_index: usize,
    pub mirror_index: usize,
    pub answer_fetch: AnswerFetch,
    pub answer_http_url: String,
    pub cert_fp: String,
    pub partition_label: String,
    pub first_boot_script: FirstBootScript,
    pub first_boot_ordering: usize,
    pub first_boot_script_text: String,
    pub first_boot_script_url: String,
    pub first_boot_file: Vec<u8>,
    pub first_boot_file_name: String,
    pub first_boot_warn: String,
    /// 已选文件说明（main.rs 按 Go 版文案生成，含正确 KiB）。
    pub first_boot_file_info: String,
    pub answer_toml_text: String,
    pub saved_answer_toml: Option<String>,
    /// main.rs 每帧按当前表单生成的 answer.toml（自定义弹窗/恢复默认用）。
    pub generated_answer: String,
    pub custom_error: String,
    pub update_msg: String,
    pub log: Vec<String>,
    pub pending_action: Option<Action>,
    pub busy: bool,
    pub prepared: bool,
    maximized: bool,
    show_custom_config: bool,
    show_advanced: bool,
    confirm: Option<ConfirmKind>,
    was_modal: bool,
    title_icon: Option<TextureHandle>,
    /// 日志框高度：按主页内容实测自动补齐/收紧，使默认状态内容
    /// 刚好填满窗口高度（不多不少、不滚动）；展开额外行时先缩日志，
    /// 缩到下限仍放不下才整页滚动。
    log_h: f32,
    last_main_content_h: f32,
    last_main_viewport_h: f32,
}

impl Default for App {
    fn default() -> Self {
        Self {
            boot_mode: BootMode::Auto,
            boot_detected_label: "自动检测：UEFI".into(),
            hostname: "pve".into(),
            root_password: String::new(),
            root_password_confirm: String::new(),
            network_mode: NetworkMode::Dhcp,
            static_ip: String::new(),
            static_prefix: "24".into(),
            static_gateway: String::new(),
            static_dns: String::new(),
            nics: vec!["自动（第一块有线网卡）".into()],
            selected_nic: 0,
            disks: vec!["自动（第一块 SATA/NVMe/SCSI 硬盘）".into()],
            selected_disk: 0,
            manual_disk: false,
            manual_disk_name: String::new(),
            iso_source: IsoSource::Online,
            local_iso_path: String::new(),
            custom_iso_url: String::new(),
            arch_index: 0,
            pve_version_index: 0,
            mirror_index: 0,
            answer_fetch: AnswerFetch::EmbeddedIso,
            answer_http_url: String::new(),
            cert_fp: String::new(),
            partition_label: "proxmox-ais".into(),
            first_boot_script: FirstBootScript::None,
            first_boot_ordering: 0,
            first_boot_script_text:
                "#!/bin/sh\n# 首次开机执行，如换源、装软件、改配置\n".into(),
            first_boot_script_url: String::new(),
            first_boot_file: Vec::new(),
            first_boot_file_name: String::new(),
            first_boot_warn: String::new(),
            first_boot_file_info: String::new(),
            answer_toml_text: String::new(),
            saved_answer_toml: None,
            generated_answer: String::new(),
            custom_error: String::new(),
            update_msg: String::new(),
            log: Vec::new(),
            pending_action: None,
            busy: false,
            prepared: false,
            maximized: false,
            show_custom_config: false,
            show_advanced: false,
            confirm: None,
            was_modal: false,
            title_icon: None,
            log_h: 150.0,
            last_main_content_h: 0.0,
            last_main_viewport_h: 0.0,
        }
    }
}

/// 全局样式（字号/间距），抽出来供无头测试与真机一致。
fn apply_styles(ctx: &egui::Context) {
    ctx.all_styles_mut(|s| {
        s.spacing.item_spacing = egui::vec2(10.0, 0.0); // 纵向间距全部显式 add_space
        s.spacing.button_padding = egui::vec2(10.0, 5.0);
        s.spacing.interact_size.y = 28.0;
        s.spacing.scroll.fade.size = 0.0; // 日志不要渐变遮罩
        s.text_styles.insert(egui::TextStyle::Body, egui::FontId::proportional(13.0));
        s.text_styles.insert(egui::TextStyle::Button, egui::FontId::proportional(13.0));
        s.text_styles.insert(egui::TextStyle::Monospace, egui::FontId::monospace(12.0));
        s.text_styles.insert(egui::TextStyle::Small, egui::FontId::proportional(12.0));
    });
}

impl App {
    pub fn new(cc: &eframe::CreationContext<'_>) -> Self {
        install_cjk_font(&cc.egui_ctx);
        let mut visuals = egui::Visuals::light();
        visuals.panel_fill = PAGE_BG;
        visuals.window_fill = Color32::WHITE;
        visuals.extreme_bg_color = Color32::WHITE;
        visuals.faint_bg_color = Color32::WHITE;
        visuals.hyperlink_color = LINK;
        visuals.selection.bg_fill = Color32::from_rgb(0xFD, 0xEF, 0xE2);
        visuals.selection.stroke = Stroke::new(1.0, ORANGE);
        for w in [
            &mut visuals.widgets.noninteractive,
            &mut visuals.widgets.inactive,
            &mut visuals.widgets.hovered,
            &mut visuals.widgets.active,
            &mut visuals.widgets.open,
        ] {
            w.bg_fill = Color32::WHITE;
            w.weak_bg_fill = Color32::WHITE;
            w.bg_stroke = Stroke::new(1.0, INPUT_BORDER);
            w.fg_stroke = Stroke::new(1.0, TEXT_MAIN);
            w.corner_radius = CornerRadius::same(6);
        }
        visuals.widgets.hovered.bg_stroke = Stroke::new(1.0, Color32::from_rgb(0x9A, 0xA3, 0xB1));
        visuals.widgets.active.bg_fill = Color32::from_rgb(0xF5, 0xF6, 0xF8);
        cc.egui_ctx.set_visuals_of(egui::Theme::Light, visuals.clone());
        cc.egui_ctx.set_visuals_of(egui::Theme::Dark, visuals);
        cc.egui_ctx.set_theme(egui::ThemePreference::Light);
        apply_styles(&cc.egui_ctx);
        let mut app = Self::default();
        app.title_icon = Some(cc.egui_ctx.load_texture(
            "app-icon",
            egui::ColorImage::from_rgba_unmultiplied(
                [128, 128],
                include_bytes!("../assets/icon-128.rgba"),
            ),
            TextureOptions::LINEAR,
        ));
        app
    }

    pub fn log(&mut self, msg: impl Into<String>) {
        self.log.push(msg.into());
    }

    pub fn target_disk_label(&self) -> String {
        if self.manual_disk && !self.manual_disk_name.trim().is_empty() {
            self.manual_disk_name.trim().to_owned()
        } else {
            self.disks
                .get(self.selected_disk)
                .cloned()
                .unwrap_or_default()
        }
    }

    fn modal_open(&self) -> bool {
        self.show_custom_config || self.show_advanced || self.confirm.is_some()
    }
}

pub fn install_cjk_font(ctx: &egui::Context) {
    const CANDIDATES: [&str; 5] = [
        r"C:\Windows\Fonts\msyh.ttc",
        r"C:\Windows\Fonts\msyh.ttf",
        r"C:\Windows\Fonts\simhei.ttf",
        "/usr/share/fonts/opentype/noto/NotoSansCJK-Regular.ttc",
        "/usr/share/fonts/truetype/noto/NotoSansCJK-Regular.ttc",
    ];
    for path in CANDIDATES {
        if let Ok(bytes) = std::fs::read(path) {
            let mut fonts = FontDefinitions::default();
            fonts
                .font_data
                .insert("cjk".to_owned(), Arc::new(FontData::from_owned(bytes)));
            for family in [FontFamily::Proportional, FontFamily::Monospace] {
                fonts
                    .families
                    .entry(family)
                    .or_default()
                    .insert(0, "cjk".to_owned());
            }
            ctx.set_fonts(fonts);
            return;
        }
    }
}

// ---------- 小部件 ----------

fn field_label(ui: &mut egui::Ui, label: &str) {
    ui.label(RichText::new(label).size(12.0).color(TEXT_MUTED));
    ui.add_space(4.0);
}

/// 标签在上 + 全宽控件。
fn field(ui: &mut egui::Ui, label: &str, add: impl FnOnce(&mut egui::Ui, f32)) {
    field_label(ui, label);
    let w = ui.available_width();
    add(ui, w);
}

/// 两列：每列标签在上、控件全宽。
fn two_col(
    ui: &mut egui::Ui,
    left: impl FnOnce(&mut egui::Ui),
    right: impl FnOnce(&mut egui::Ui),
) {
    let total = ui.available_width();
    let col = (total - 16.0) / 2.0;
    ui.horizontal_top(|ui| {
        ui.spacing_mut().item_spacing.x = 16.0;
        ui.vertical(|ui| {
            ui.set_width(col);
            left(ui);
        });
        ui.vertical(|ui| {
            ui.set_width(col);
            right(ui);
        });
    });
}

fn card(ui: &mut egui::Ui, title: &str, add: impl FnOnce(&mut egui::Ui)) {
    card_trail(ui, title, 12.0, add)
}

fn card_trail(ui: &mut egui::Ui, title: &str, trailing: f32, add: impl FnOnce(&mut egui::Ui)) {
    Frame::default()
        .fill(Color32::WHITE)
        .stroke(Stroke::new(1.0, CARD_BORDER))
        .corner_radius(CornerRadius::same(6))
        .inner_margin(Margin {
            left: 16,
            right: 16,
            top: 12,
            bottom: 14,
        })
        .show(ui, |ui| {
            ui.set_width(ui.available_width());
            ui.horizontal(|ui| {
                ui.spacing_mut().item_spacing.x = 8.0;
                let (r, _) = ui.allocate_exact_size(egui::vec2(3.0, 14.0), Sense::hover());
                ui.painter().rect_filled(r, CornerRadius::same(1), ORANGE);
                ui.label(RichText::new(title).size(13.0).color(TEXT_MAIN));
            });
            ui.add_space(10.0);
            add(ui);
        });
    if trailing > 0.0 {
        ui.add_space(trailing);
    }
}

/// 下拉菜单最大高度：按选项数展开，选项少全显示不用滚，
/// 最多约 8 项，更多才滚动（Go 版行高 34）。
/// 注意 ComboBox::height 是菜单最大高度，不是按钮高度
/// （按钮高度由 spacing.interact_size.y = 28 决定）；
/// 之前误设 .height(28.0) 导致菜单只露两行、要滚轮滑动。
fn combo_menu_height(count: usize) -> f32 {
    // 每项约 28 高 + 2 间距 + 内边距，按 36/项算足够全显
    (count.clamp(1, 8) as f32 * 36.0 + 8.0).min(280.0)
}

/// 下拉已选项：文字后不拼 ✓ 字符（雅黑缺字显方框），
/// 在行右侧矢量绘制对勾（同 Go 版橙色 ✓）。
fn combo_item<T: Copy + PartialEq>(ui: &mut egui::Ui, current: &mut T, item: T, text: String) {
    let selected = item == *current;
    let resp = ui.selectable_value(current, item, text);
    if selected {
        let rect = resp.rect;
        let c = egui::pos2(rect.right() - 14.0, rect.center().y);
        let p = ui.painter();
        // 垫选中底色，遮住长文字截断处，避免对勾压字
        p.rect_filled(
            egui::Rect::from_center_size(c, egui::vec2(16.0, 16.0)),
            CornerRadius::same(4),
            Color32::from_rgb(0xFD, 0xEF, 0xE2),
        );
        let stroke = Stroke::new(1.8, ORANGE);
        p.line_segment(
            [egui::pos2(c.x - 5.0, c.y + 0.5), egui::pos2(c.x - 1.5, c.y + 4.0)],
            stroke,
        );
        p.line_segment(
            [egui::pos2(c.x - 1.5, c.y + 4.0), egui::pos2(c.x + 5.0, c.y - 4.0)],
            stroke,
        );
    }
}

fn combo<T: Copy + PartialEq>(
    ui: &mut egui::Ui,
    salt: &str,
    current: &mut T,
    all: &[T],
    label: impl Fn(T) -> String,
    width: f32,
) {
    white_combo(ui, |ui| {
        ComboBox::from_id_salt(salt)
            .selected_text(label(*current))
            .width(width)
            .height(combo_menu_height(all.len()))
            .show_ui(ui, |ui| {
                combo_popup_style(ui);
                ui.spacing_mut().item_spacing.y = 2.0;
                for &item in all {
                    combo_item(ui, current, item, label(item));
                }
            });
    });
}

fn index_combo(ui: &mut egui::Ui, salt: &str, current: &mut usize, options: &[String], width: f32) {
    let selected = options.get(*current).cloned().unwrap_or_default();
    white_combo(ui, |ui| {
        ComboBox::from_id_salt(salt)
            .selected_text(selected)
            .width(width)
            .height(combo_menu_height(options.len()))
            .truncate()
            .show_ui(ui, |ui| {
                combo_popup_style(ui);
                // 下拉项单行截断省略，不换行撑高（硬盘序列号很长）
                ui.style_mut().wrap_mode = Some(egui::TextWrapMode::Truncate);
                ui.spacing_mut().item_spacing.y = 2.0;
                for (i, opt) in options.iter().enumerate() {
                    combo_item(ui, current, i, opt.clone());
                }
            });
    });
}

fn input_frame() -> Frame {
    Frame::default()
        .fill(Color32::WHITE)
        .stroke(Stroke::new(1.0, INPUT_BORDER))
        .corner_radius(CornerRadius::same(6))
        .inner_margin(Margin { left: 10, right: 10, top: 5, bottom: 5 })
}

fn text_input(ui: &mut egui::Ui, value: &mut String, hint: &str, width: f32) {
    ui.add_sized(
        [width, 28.0],
        TextEdit::singleline(value)
            .frame(input_frame())
            .hint_text(hint)
            .desired_width(width - 18.0),
    );
}

fn password_input(ui: &mut egui::Ui, value: &mut String, width: f32) {
    ui.add_sized(
        [width, 28.0],
        TextEdit::singleline(value)
            .frame(input_frame())
            .password(true)
            .desired_width(width - 18.0),
    );
}

/// 下拉框白底边框：局部覆盖 widgets 颜色，不靠全局主题。
/// hover/展开时边框变橙（同 Go 版）+ 底色微灰，划过有明确样式；
/// 之前 hovered 底色也是纯白，只剩边框变色，很不明显。
fn white_combo<R>(ui: &mut egui::Ui, add: impl FnOnce(&mut egui::Ui) -> R) -> R {
    ui.scope(|ui| {
        let v = &mut ui.style_mut().visuals.widgets;
        for w in [&mut v.noninteractive, &mut v.inactive, &mut v.hovered, &mut v.active, &mut v.open] {
            w.bg_fill = Color32::WHITE;
            w.weak_bg_fill = Color32::WHITE;
            w.bg_stroke = Stroke::new(1.0, INPUT_BORDER);
            w.fg_stroke = Stroke::new(1.0, TEXT_MAIN);
            w.corner_radius = CornerRadius::same(6);
            w.expansion = 0.0;
        }
        let hover_bg = Color32::from_rgb(0xF3, 0xF4, 0xF6);
        v.hovered.bg_fill = hover_bg;
        v.hovered.weak_bg_fill = hover_bg;
        v.hovered.bg_stroke = Stroke::new(1.0, ORANGE);
        v.active.bg_fill = hover_bg;
        v.active.weak_bg_fill = hover_bg;
        v.active.bg_stroke = Stroke::new(1.0, ORANGE);
        v.open.bg_fill = hover_bg;
        v.open.weak_bg_fill = hover_bg;
        v.open.bg_stroke = Stroke::new(1.0, ORANGE);
        add(ui)
    }).inner
}

/// 下拉选项列表的 hover 样式（同 Go 版：未选项 hover 灰底 F3F4F6，
/// 已选项保持浅橙底+橙字，由 selectable 的 selected 样式覆盖）。
/// 在 ComboBox 弹层闭包里调用，覆盖 white_combo 的触发框样式。
fn combo_popup_style(ui: &mut egui::Ui) {
    let v = &mut ui.style_mut().visuals.widgets;
    for w in [&mut v.noninteractive, &mut v.inactive, &mut v.hovered, &mut v.active, &mut v.open] {
        w.bg_fill = Color32::WHITE;
        w.weak_bg_fill = Color32::WHITE;
        w.bg_stroke = Stroke::NONE;
        w.fg_stroke = Stroke::new(1.0, TEXT_MAIN);
        w.corner_radius = CornerRadius::same(6);
        w.expansion = 0.0;
    }
    let hover_bg = Color32::from_rgb(0xF3, 0xF4, 0xF6);
    v.hovered.bg_fill = hover_bg;
    v.hovered.weak_bg_fill = hover_bg;
    let active_bg = Color32::from_rgb(0xE8, 0xEA, 0xEE);
    v.active.bg_fill = active_bg;
    v.active.weak_bg_fill = active_bg;
}

fn desc(ui: &mut egui::Ui, text: &str) {
    // Go 版 labelMulti 行高 1.45 倍
    ui.label(
        RichText::new(text)
            .size(12.0)
            .color(TEXT_MUTED)
            .line_height(Some(17.4)),
    );
}

/// 颜色按比例压暗（同 Go 版 btn hover：bg * 0.92）。
fn darken(c: Color32, f: f32) -> Color32 {
    Color32::from_rgb(
        (c.r() as f32 * f) as u8,
        (c.g() as f32 * f) as u8,
        (c.b() as f32 * f) as u8,
    )
}

/// 带 hover/按下样式的按钮：底色走 widgets 状态色（inactive/hovered/
/// active），不调用 Button::fill/stroke——那两个会覆盖掉 hover 效果
/// （egui 文档明说），正是之前鼠标划过按钮毫无变化的原因。
/// hover 底色压暗到 0.92（同 Go 版：白底变灰、橙底变深橙），
/// 按下/键盘聚焦同 hover 色，点击后释放焦点避免颜色卡住。
/// enabled=false 时各状态同色、无 hover、点击不生效（不走
/// add_enabled 的整体淡化，禁用色由调用方给准，如立即重启深灰）。
fn styled_button(
    ui: &mut egui::Ui,
    text: &str,
    size: [f32; 2],
    base: Color32,
    fg: Color32,
    border: Stroke,
    enabled: bool,
) -> bool {
    let hover_bg = if enabled { darken(base, 0.92) } else { base };
    let resp = ui
        .scope(|ui| {
            let v = &mut ui.style_mut().visuals.widgets;
            for w in [
                &mut v.noninteractive,
                &mut v.inactive,
                &mut v.hovered,
                &mut v.active,
                &mut v.open,
            ] {
                w.bg_fill = base;
                w.weak_bg_fill = base;
                w.bg_stroke = border;
                w.fg_stroke = Stroke::new(1.0, fg);
                w.corner_radius = CornerRadius::same(6);
                w.expansion = 0.0;
            }
            v.hovered.bg_fill = hover_bg;
            v.hovered.weak_bg_fill = hover_bg;
            v.active.bg_fill = hover_bg;
            v.active.weak_bg_fill = hover_bg;
            // size 是最小尺寸，文字更宽时自动撑开（同 Go 版 padX 按钮）
            ui.add(
                Button::new(RichText::new(text).size(13.0).color(fg))
                    .corner_radius(CornerRadius::same(6))
                    .min_size(egui::vec2(size[0], size[1])),
            )
        })
        .inner;
    if resp.clicked() {
        resp.surrender_focus();
    }
    enabled && resp.clicked()
}

fn plain_button(ui: &mut egui::Ui, text: &str, size: [f32; 2]) -> bool {
    styled_button(
        ui,
        text,
        size,
        Color32::WHITE,
        TEXT_MAIN,
        Stroke::new(1.0, INPUT_BORDER),
        true,
    )
}

/// 链接样式文字（同 Go 版 linkLabel）：蓝色下划线，hover 变橙、
/// 手型光标，按下深橙。egui 自带 hyperlink 只有手型光标、
/// 颜色不变，所以自己画。返回是否点击。
fn link_label(ui: &mut egui::Ui, text: &str) -> bool {
    let galley = ui
        .painter()
        .layout_no_wrap(text.to_owned(), egui::FontId::proportional(12.0), LINK);
    let (rect, resp) = ui.allocate_exact_size(galley.size(), Sense::click());
    let color = if resp.is_pointer_button_down_on() {
        darken(ORANGE, 0.92)
    } else if resp.hovered() || resp.has_focus() {
        ORANGE
    } else {
        LINK
    };
    if resp.hovered() {
        ui.set_cursor_icon(CursorIcon::PointingHand);
    }
    ui.painter().galley(rect.min, galley, color);
    ui.painter().line_segment(
        [
            egui::pos2(rect.left(), rect.bottom() - 1.0),
            egui::pos2(rect.right(), rect.bottom() - 1.0),
        ],
        Stroke::new(1.0, color),
    );
    if resp.clicked() {
        resp.surrender_focus();
    }
    resp.clicked()
}

fn link_to(ui: &mut egui::Ui, text: &str, url: &str) {
    if link_label(ui, text) {
        ui.ctx().open_url(egui::OpenUrl::new_tab(url));
    }
}

/// 警告行：矢量三角叹号 + 红字（Go 版 ⚠，雅黑缺字时不显方框）。
fn warn_label(ui: &mut egui::Ui, text: &str) {
    ui.horizontal(|ui| {
        ui.spacing_mut().item_spacing.x = 5.0;
        let (rect, _) = ui.allocate_exact_size(egui::vec2(14.0, 14.0), Sense::hover());
        let p = ui.painter();
        let top = egui::pos2(rect.center().x, rect.top() + 1.0);
        let bl = egui::pos2(rect.left() + 1.0, rect.bottom() - 1.0);
        let br = egui::pos2(rect.right() - 1.0, rect.bottom() - 1.0);
        let st = Stroke::new(1.4, DANGER);
        p.line_segment([top, bl], st);
        p.line_segment([bl, br], st);
        p.line_segment([br, top], st);
        let cx = rect.center().x;
        p.line_segment(
            [egui::pos2(cx, rect.top() + 5.0), egui::pos2(cx, rect.top() + 9.0)],
            st,
        );
        p.circle_filled(egui::pos2(cx, rect.bottom() - 3.0), 1.0, DANGER);
        ui.label(RichText::new(text).size(12.0).color(DANGER));
    });
}

fn orange_button(ui: &mut egui::Ui, text: &str, size: [f32; 2], enabled: bool) -> bool {
    styled_button(
        ui,
        text,
        size,
        if enabled {
            ORANGE
        } else {
            Color32::from_rgb(0xC9, 0xCE, 0xD6)
        },
        Color32::WHITE,
        Stroke::NONE,
        enabled,
    )
}

/// 四边四角缩放区几何：边宽 6dp、角 12dp，边区夹在两角之间不重叠。
fn resize_zones(rect: egui::Rect) -> [(egui::Rect, ResizeDirection, CursorIcon); 8] {
    const EDGE: f32 = 6.0;
    const CORNER: f32 = 12.0;
    let (l, t, r, b) = (rect.left(), rect.top(), rect.right(), rect.bottom());
    let zone = |x0: f32, y0: f32, x1: f32, y1: f32| {
        egui::Rect::from_min_max(egui::pos2(x0, y0), egui::pos2(x1, y1))
    };
    [
        (zone(l + CORNER, t, r - CORNER, t + EDGE), ResizeDirection::North, CursorIcon::ResizeNorth),
        (zone(l + CORNER, b - EDGE, r - CORNER, b), ResizeDirection::South, CursorIcon::ResizeSouth),
        (zone(l, t + CORNER, l + EDGE, b - CORNER), ResizeDirection::West, CursorIcon::ResizeWest),
        (zone(r - EDGE, t + CORNER, r, b - CORNER), ResizeDirection::East, CursorIcon::ResizeEast),
        (zone(l, t, l + CORNER, t + CORNER), ResizeDirection::NorthWest, CursorIcon::ResizeNorthWest),
        (zone(r - CORNER, t, r, t + CORNER), ResizeDirection::NorthEast, CursorIcon::ResizeNorthEast),
        (zone(l, b - CORNER, l + CORNER, b), ResizeDirection::SouthWest, CursorIcon::ResizeSouthWest),
        (zone(r - CORNER, b - CORNER, r, b), ResizeDirection::SouthEast, CursorIcon::ResizeSouthEast),
    ]
}

fn draw_x(p: &egui::Painter, c: egui::Pos2, d: f32, color: Color32) {
    let st = Stroke::new(1.6, color);
    p.line_segment([c + egui::vec2(-d, -d), c + egui::vec2(d, d)], st);
    p.line_segment([c + egui::vec2(d, -d), c + egui::vec2(-d, d)], st);
}

// ---------- 界面 ----------

impl App {
    fn title_bar(&mut self, ui: &mut egui::Ui) {
        let ctx = ui.ctx().clone();
        let (rect, resp) = ui.allocate_exact_size(
            egui::vec2(ui.available_width(), TITLEBAR_H),
            Sense::click_and_drag(),
        );
        let p = ui.painter();
        p.rect_filled(rect, CornerRadius::ZERO, TITLEBAR_BG);
        // 左图标：与 exe/任务栏同一张 icon.png 纹理
        let icon = egui::Rect::from_min_size(
            rect.left_top() + egui::vec2(14.0, 8.5),
            egui::vec2(40.0, 40.0),
        );
        if let Some(tex) = &self.title_icon {
            p.image(
                tex.id(),
                icon,
                egui::Rect::from_min_max(egui::pos2(0.0, 0.0), egui::pos2(1.0, 1.0)),
                Color32::WHITE,
            );
        }
        p.text(
            rect.left_top() + egui::vec2(64.0, 13.0),
            Align2::LEFT_TOP,
            "Proxmox VE 一键安装",
            egui::FontId::proportional(16.0),
            Color32::WHITE,
        );
        p.text(
            rect.left_top() + egui::vec2(64.0, 32.0),
            Align2::LEFT_TOP,
            "重启后自动安装 · 目标硬盘将被清空，请先备份",
            egui::FontId::proportional(12.0),
            Color32::from_rgb(0xB9, 0xBF, 0xC9),
        );
        // 橙线在标题栏底部（hover 底色不盖它，见 title_buttons 高度）
        let line = egui::Rect::from_min_size(
            egui::pos2(rect.left(), rect.bottom() - 3.0),
            egui::vec2(rect.width(), 3.0),
        );
        p.rect_filled(line, CornerRadius::ZERO, ORANGE);
        if resp.drag_started() && resp.interact_pointer_pos().map_or(false, |pos| pos.x < rect.right() - 150.0) {
            ctx.send_viewport_cmd(ViewportCommand::StartDrag);
        }
        if resp.double_clicked() {
            self.maximized = !self.maximized;
            ctx.send_viewport_cmd(ViewportCommand::Maximized(self.maximized));
        }
    }

    /// 右上三按钮：单独 Foreground 层，弹窗变灰时仍可点；无底色，关闭 hover 红，
    /// hover 底色只到橙线上方。弹窗时图标变灰，hover 恢复亮色。
    fn title_buttons(&mut self, ctx: &egui::Context) {
        let screen = ctx.content_rect();
        let dimmed = self.modal_open();
        Area::new(egui::Id::unique("title_buttons"))
            .order(Order::Foreground)
            .fixed_pos(egui::pos2(screen.right() - 138.0, 0.0))
            .show(ctx, |ui| {
                ui.spacing_mut().item_spacing.x = 0.0;
                ui.horizontal(|ui| {
                    for i in 0..3 {
                        let (rect, resp) =
                            ui.allocate_exact_size(egui::vec2(46.0, TITLEBAR_H - 3.0), Sense::click());
                        let hovered = resp.hovered();
                        if hovered || resp.is_pointer_button_down_on() {
                            let fill = if resp.is_pointer_button_down_on() {
                                if i == 2 {
                                    Color32::from_rgb(0xC4, 0x2B, 0x1C)
                                } else {
                                    Color32::from_rgb(0x2B, 0x30, 0x39)
                                }
                            } else if i == 2 {
                                Color32::from_rgb(0xE8, 0x11, 0x23)
                            } else {
                                Color32::from_rgb(0x3A, 0x40, 0x4B)
                            };
                            ui.painter().rect_filled(rect, CornerRadius::ZERO, fill);
                        }
                        let color = if hovered {
                            Color32::WHITE
                        } else if dimmed {
                            // 遮罩 14161B/alpha8C 压暗白色的等效色（同 Go dimOverBackdrop）
                            Color32::from_rgb(0x62, 0x64, 0x68)
                        } else {
                            Color32::WHITE
                        };
                        let c = rect.center();
                        let st = Stroke::new(1.5, color);
                        match i {
                            0 => { ui.painter().line_segment([c + egui::vec2(-5.0, 0.0), c + egui::vec2(5.0, 0.0)], st); }
                            1 => {
                                let r = egui::Rect::from_center_size(c, egui::vec2(10.0, 10.0));
                                ui.painter().rect_stroke(r, CornerRadius::ZERO, st, egui::StrokeKind::Middle);
                                if self.maximized {
                                    let r2 = r.translate(egui::vec2(2.5, -2.5));
                                    ui.painter().rect_stroke(r2, CornerRadius::ZERO, st, egui::StrokeKind::Middle);
                                }
                            }
                            _ => draw_x(ui.painter(), c, 5.0, color),
                        }
                        if resp.clicked() {
                            match i {
                                0 => ctx.send_viewport_cmd(ViewportCommand::Minimized(true)),
                                1 => {
                                    self.maximized = !self.maximized;
                                    ctx.send_viewport_cmd(ViewportCommand::Maximized(
                                        self.maximized,
                                    ));
                                }
                                _ => ctx.send_viewport_cmd(ViewportCommand::Close),
                            }
                        }
                    }
                });
            });
    }

    /// 无边框窗口四边四角拖拽缩放区（同 Go 版 Gio Decorated(false)
    /// 仍保留的系统缩放边）：边 6dp、角 12dp，hover 变对应方向箭头，
    /// 按下拖动发 BeginResize 交 winit/系统接管（最小尺寸由
    /// with_min_inner_size 兜底）。最大化时不设（同系统行为）。
    /// 放在 Foreground 最上层：弹窗打开时也能缩放窗口；
    /// 顶边/右上角与标题栏按钮重叠的 6/12dp 按系统惯例优先缩放。
    fn resize_edges(&self, ctx: &egui::Context) {
        if self.maximized {
            return;
        }
        for (i, (rect, dir, cursor)) in resize_zones(ctx.content_rect()).into_iter().enumerate() {
            Area::new(egui::Id::unique(("resize_edge", i)))
                .order(Order::Foreground)
                .fixed_pos(rect.min)
                .show(ctx, |ui| {
                    let (_, resp) =
                        ui.allocate_exact_size(rect.size(), Sense::click_and_drag());
                    if resp.hovered() {
                        ui.set_cursor_icon(cursor);
                    }
                    if resp.drag_started() {
                        ctx.send_viewport_cmd(ViewportCommand::BeginResize(dir));
                    }
                });
        }
    }

    fn basic_card(&mut self, ui: &mut egui::Ui) {
        card_trail(ui, "基本设置", 10.0, |ui| {
            let detected = self.boot_detected_label.clone();
            two_col(
                ui,
                |ui| {
                    field(ui, "引导方式", |ui, w| {
                        combo(ui, "boot_mode", &mut self.boot_mode, &BootMode::ALL, |m| {
                            if m == BootMode::Auto {
                                detected.clone()
                            } else {
                                m.label().to_string()
                            }
                        }, w);
                    });
                },
                |ui| {
                    field(ui, "主机名", |ui, w| {
                        text_input(ui, &mut self.hostname, "pve", w);
                    });
                },
            );
            ui.add_space(8.0);
            two_col(
                ui,
                |ui| {
                    field(ui, "root 密码（至少 8 位）", |ui, w| {
                        password_input(ui, &mut self.root_password, w);
                    });
                },
                |ui| {
                    field(ui, "确认密码", |ui, w| {
                        password_input(ui, &mut self.root_password_confirm, w);
                    });
                },
            );
        });
    }

    fn network_card(&mut self, ui: &mut egui::Ui) {
        card_trail(ui, "网络", 10.0, |ui| {
            two_col(
                ui,
                |ui| {
                    field(ui, "网络方式", |ui, w| {
                        combo(
                            ui,
                            "network_mode",
                            &mut self.network_mode,
                            &NetworkMode::ALL,
                            |m| m.label().to_string(),
                            w,
                        );
                    });
                },
                |ui| {
                    field(ui, "网卡", |ui, w| {
                        index_combo(ui, "nic", &mut self.selected_nic, &self.nics.clone(), w);
                    });
                },
            );
            if self.network_mode == NetworkMode::Static {
                ui.add_space(10.0);
                two_col(
                    ui,
                    |ui| {
                        field(ui, "IP 地址 / 前缀", |ui, w| {
                            ui.horizontal(|ui| {
                                ui.spacing_mut().item_spacing.x = 6.0;
                                text_input(ui, &mut self.static_ip, "192.168.1.10", w - 76.0);
                                ui.label("/");
                                text_input(ui, &mut self.static_prefix, "24", 52.0);
                            });
                        });
                    },
                    |ui| {
                        field(ui, "网关", |ui, w| {
                            text_input(ui, &mut self.static_gateway, "192.168.1.1", w);
                        });
                    },
                );
                ui.add_space(10.0);
                field(ui, "DNS", |ui, w| {
                    text_input(ui, &mut self.static_dns, "192.168.1.1", w);
                });
            }
        });
    }

    fn hardware_card(&mut self, ui: &mut egui::Ui) {
        card_trail(ui, "硬件", 10.0, |ui| {
            field(ui, "目标硬盘（将被清空）", |ui, w| {
                let mut opts = self.disks.clone();
                opts.push("手动输入 Linux 盘名".into());
                index_combo(ui, "disk", &mut self.selected_disk, &opts, w);
            });
            self.manual_disk = self.selected_disk >= self.disks.len();
            if self.manual_disk {
                ui.add_space(10.0);
                field(ui, "手动盘名", |ui, w| {
                    text_input(ui, &mut self.manual_disk_name, "如 sda / nvme0n1", w);
                });
            }
        });
    }

    fn iso_card(&mut self, ui: &mut egui::Ui) {
        card_trail(ui, "ISO 来源", 10.0, |ui| {
            match self.iso_source {
                IsoSource::Online => {
                    two_col(
                        ui,
                        |ui| {
                            field(ui, "来源", |ui, w| {
                                combo(
                                    ui,
                                    "iso_source",
                                    &mut self.iso_source,
                                    &IsoSource::ALL,
                                    |m| m.label().to_string(),
                                    w,
                                );
                            });
                        },
                        |ui| {
                            field(ui, "架构", |ui, w| {
                                let opts: Vec<String> =
                                    ARCH_OPTIONS.iter().map(|s| s.to_string()).collect();
                                let before = self.arch_index;
                                index_combo(ui, "arch", &mut self.arch_index, &opts, w);
                                if self.arch_index != before {
                                    self.pve_version_index = 0;
                                }
                            });
                        },
                    );
                    ui.add_space(8.0);
                    let versions: Vec<String> = if self.arch_index == 1 {
                        vec!["PVE 9.3-1".into(), "PVE 9.2-1".into()]
                    } else {
                        vec![
                            "PVE 9.3-1".into(),
                            "PVE 9.2-1".into(),
                            "PVE 9.1-1".into(),
                            "PVE 8.4-1".into(),
                        ]
                    };
                    if self.pve_version_index >= versions.len() {
                        self.pve_version_index = 0;
                    }
                    two_col(
                        ui,
                        |ui| {
                            field(ui, "PVE 版本（官方自动安装需 8.2+）", |ui, w| {
                                index_combo(
                                    ui,
                                    "pve_version",
                                    &mut self.pve_version_index,
                                    &versions,
                                    w,
                                );
                            });
                        },
                        |ui| {
                            field(ui, "下载源", |ui, w| {
                                let opts: Vec<String> =
                                    MIRROR_OPTIONS.iter().map(|s| s.to_string()).collect();
                                index_combo(ui, "mirror", &mut self.mirror_index, &opts, w);
                            });
                        },
                    );
                }
                IsoSource::Local => {
                    field(ui, "来源", |ui, w| {
                        combo(
                            ui,
                            "iso_source",
                            &mut self.iso_source,
                            &IsoSource::ALL,
                            |m| m.label().to_string(),
                            w,
                        );
                    });
                    ui.add_space(10.0);
                    field(ui, "本地 ISO（8.2 及以上原版镜像）", |ui, w| {
                        ui.horizontal(|ui| {
                            ui.spacing_mut().item_spacing.x = 8.0;
                            text_input(ui, &mut self.local_iso_path, "选择或粘贴 ISO 路径", w - 66.0);
                            if plain_button(ui, "浏览…", [58.0, 28.0]) {
                                self.pending_action = Some(Action::BrowseLocalIso);
                            }
                        });
                    });
                }
                IsoSource::CustomUrl => {
                    field(ui, "来源", |ui, w| {
                        combo(
                            ui,
                            "iso_source",
                            &mut self.iso_source,
                            &IsoSource::ALL,
                            |m| m.label().to_string(),
                            w,
                        );
                    });
                    ui.add_space(10.0);
                    field(ui, "自定义下载链接", |ui, w| {
                        text_input(
                            ui,
                            &mut self.custom_iso_url,
                            "https://…/proxmox-ve_9.3-1.iso",
                            w,
                        );
                    });
                }
            }
        });
    }

    fn action_row(&mut self, ui: &mut egui::Ui) {
        ui.add_space(2.0); // ISO 卡尾距 10 + 2 = 按钮行上距 12（主页略收紧）
        ui.horizontal(|ui| {
            ui.spacing_mut().item_spacing.x = 10.0;
            if orange_button(
                ui,
                if self.busy { "制作中…" } else { "开始制作" },
                [108.0, 36.0],
                !self.busy,
            ) {
                self.confirm = Some(ConfirmKind::StartInstall);
            }
            // 立即重启：制作完成前深灰底白字禁用（同 Go 版截图），不走
            // egui disabled 淡化；制作完成后白底深字。禁用时点击不生效。
            let reboot_enabled = self.prepared && !self.busy;
            let reboot_clicked = styled_button(
                ui,
                "立即重启",
                [88.0, 36.0],
                if reboot_enabled {
                    Color32::WHITE
                } else {
                    Color32::from_rgb(0x6E, 0x75, 0x7F)
                },
                if reboot_enabled { TEXT_MAIN } else { Color32::WHITE },
                if reboot_enabled {
                    Stroke::new(1.0, INPUT_BORDER)
                } else {
                    Stroke::NONE
                },
                reboot_enabled,
            );
            if reboot_clicked {
                self.confirm = Some(ConfirmKind::RebootNow);
            }
            let custom_label = if self.saved_answer_toml.is_some() {
                "自定义配置（已自定义）"
            } else {
                "自定义配置"
            };
            if plain_button(ui, custom_label, [80.0, 36.0]) {
                self.answer_toml_text = self
                    .saved_answer_toml
                    .clone()
                    .unwrap_or_else(|| self.generated_answer.clone());
                self.custom_error.clear();
                self.show_custom_config = true;
            }
            if plain_button(ui, "高级", [54.0, 36.0]) {
                self.show_advanced = true;
            }
            ui.add_space(12.0);
            warn_label(ui, "重启将清空目标硬盘，包括 Windows");
        });
        ui.add_space(10.0);
    }

    fn log_card(&mut self, ui: &mut egui::Ui) {
        card_trail(ui, "日志", 0.0, |ui| {
            Frame::default()
                .fill(LOG_BG)
                .corner_radius(CornerRadius::same(6))
                .inner_margin(Margin { left: 12, right: 12, top: 8, bottom: 8 })
                .show(ui, |ui| {
                    ui.set_width(ui.available_width());
                    ScrollArea::vertical()
                        .id_salt("log_scroll")
                        .stick_to_bottom(true)
                        .max_height(self.log_h)
                        .min_scrolled_height(self.log_h)
                        .auto_shrink([false, false])
                        .show(ui, |ui| {
                            ui.spacing_mut().item_spacing.y = 4.0; // 行高 16（字号 12）
                            for line in &self.log {
                                ui.add(
                                    Label::new(
                                        RichText::new(line)
                                            .monospace()
                                            .size(12.0)
                                            .color(LOG_TEXT),
                                    )
                                    .wrap(),
                                );
                            }
                        });
                });
        });
    }

    fn bottom_bar(&mut self, ui: &mut egui::Ui) {
        // Go 版：白底 + 顶边框，高 36，左右边距 16，字号 12，链接下划线
        let (sep, _) =
            ui.allocate_exact_size(egui::vec2(ui.available_width(), 1.0), Sense::hover());
        ui.painter().rect_filled(sep, CornerRadius::ZERO, INPUT_BORDER);
        ui.horizontal(|ui| {
            ui.set_min_height(35.0);
            ui.spacing_mut().item_spacing.x = 12.0;
            ui.label(
                RichText::new(format!("v{VERSION}"))
                    .size(12.0)
                    .color(TEXT_MUTED),
            );
            link_to(ui, "GitHub 项目 ↗", GITHUB_URL);
            ui.with_layout(Layout::right_to_left(Align::Center), |ui| {
                ui.spacing_mut().item_spacing.x = 12.0;
                if link_label(ui, "检查更新") {
                    self.pending_action = Some(Action::CheckUpdate);
                }
                if !self.update_msg.is_empty() {
                    ui.label(RichText::new(&self.update_msg).size(12.0).color(TEXT_MUTED));
                }
            });
        });
    }

    // ---------- 弹窗 ----------

    fn dim(&self, ctx: &egui::Context) {
        // 全屏遮罩 14161B/alpha8C（同 Go colBackdrop）+ 透明点击拦截层，
        // 主界面不走 egui disable 淡化，避免双重变灰。
        let rect = ctx.content_rect();
        Area::new(egui::Id::unique("modal_dim"))
            .order(Order::Middle)
            .fixed_pos(rect.min)
            .show(ctx, |ui| {
                let (r, _) = ui.allocate_exact_size(rect.size(), Sense::click_and_drag());
                ui.painter().rect_filled(
                    r,
                    CornerRadius::ZERO,
                    Color32::from_rgba_unmultiplied(0x14, 0x16, 0x1B, 0x8C),
                );
            });
    }

    /// 居中弹窗外框：标题行固定（不随内容滚动），宽度统一 680（小窗封顶）。
    /// 所有弹窗（确认/自定义/高级）共用此函数，在标题栏下方区域
    /// 水平垂直居中：全窗中心再下移 TITLEBAR_H/2，
    /// 即 (TITLEBAR_H + 窗高) / 2 处，不再顶部锚定。
    /// 高度按内容自适应：上限为标题栏下方可用区（标题栏下 12 + 底部 12，
    /// 同 Go 版 modalCenter），再与 max_h_cap 取小（高级 880 同 Go 版）；
    /// 内容放得下时弹窗只占内容高，不留空白、不用滚动。
    fn dialog(
        ctx: &egui::Context,
        id: &str,
        title: &str,
        width: f32,
        show_close: bool, // 只有高级弹窗有 ×（同 Go 版）
        title_gap: f32,
        max_h_cap: f32,
        body: impl FnOnce(&mut egui::Ui),
    ) -> bool {
        // 返回 true = 点了标题行 ×
        let screen = ctx.content_rect();
        let w = width.min(screen.width() - 24.0).max(320.0);
        // 标题栏下方可用高：顶边最低在标题栏下 12，底边留 12
        let max_h = (screen.height() - TITLEBAR_H - 24.0)
            .min(max_h_cap)
            .max(240.0);
        let mut close = false;
        let area = Area::new(egui::Id::unique(id))
            .order(Order::Foreground)
            // egui Area 默认尺寸只有 600x400，且上一帧尺寸会成为本帧
            // max_rect：不给足默认高，内部 ScrollArea 永远长不大
            // （高级弹窗曾被卡在约 370 高、内容截断要滚动）。
            .default_size(egui::vec2(w, max_h))
            .anchor(Align2::CENTER_CENTER, egui::vec2(0.0, TITLEBAR_H / 2.0))
            .show(ctx, |ui| {
                Frame::default()
                    .fill(Color32::WHITE)
                    .corner_radius(CornerRadius::same(6))
                    .shadow(Shadow {
                        offset: [0, 8],
                        blur: 24,
                        spread: 0,
                        color: Color32::from_black_alpha(70),
                    })
                    .inner_margin(Margin {
                        left: 20,
                        right: 20,
                        top: 16,
                        bottom: 16,
                    })
                    .show(ui, |ui| {
                        ui.set_width(w - 40.0);
                        // 每帧把可用高撑到上限（扣上下内边距 32）：
                        // Area 的 max_rect 是上一帧弹窗尺寸，内容变高时
                        // （如高级切 HTTP 多出字段）不撑开就长不回去；
                        // 实际高度仍由内容 min_size 决定，内容少自动收紧。
                        ui.set_max_height(max_h - 32.0);
                        ui.horizontal(|ui| {
                            ui.label(RichText::new(title).size(15.0).color(TEXT_MAIN));
                            if show_close {
                            ui.with_layout(Layout::right_to_left(Align::Center), |ui| {
                                let (rect, resp) = ui.allocate_exact_size(
                                    egui::vec2(28.0, 28.0),
                                    Sense::click(),
                                );
                                let mut fg = TEXT_MUTED;
                                if resp.hovered() {
                                    fg = TEXT_MAIN;
                                    ui.painter().rect_filled(
                                        rect,
                                        CornerRadius::same(6),
                                        if resp.is_pointer_button_down_on() {
                                            Color32::from_rgb(0xE2, 0xE6, 0xEC)
                                        } else {
                                            Color32::from_rgb(0xF0, 0xF2, 0xF5)
                                        },
                                    );
                                }
                                draw_x(ui.painter(), rect.center(), 5.0, fg);
                                if resp.clicked() {
                                    close = true;
                                }
                            });
                            }
                        });
                        ui.add_space(title_gap);
                        body(ui);
                    });
            });
        // 内容高度变化的那一帧，Area 按旧尺寸定位、新尺寸绘制，
        // 中心会偏；下一帧锚点才按新尺寸居中，主动要一帧重绘对齐。
        let center = area.response.rect.center();
        let want = egui::pos2(
            screen.center().x,
            screen.min.y + (TITLEBAR_H + screen.height()) / 2.0,
        );
        if (center - want).length() > 0.5 {
            ctx.request_repaint();
        }
        close
    }

    fn custom_config_dialog(&mut self, ctx: &egui::Context) {
        if !self.show_custom_config {
            return;
        }
        self.dim(ctx);
        let screen_h = ctx.content_rect().height();
        let mut close = false;
        let mut save = false;
        let mut cancel = false;
        let mut restore = false;
        let x = Self::dialog(ctx, "custom_dialog", "自定义配置（answer.toml）", DIALOG_W, false, 8.0, f32::MAX, |ui| {
            desc(
                ui,
                "下面是按当前界面选项实时生成的无人值守配置，可直接编辑（如文件系统、时区、SSH 公钥、ZFS/LVM 参数）。保存后开始制作将使用编辑版，不再用自动生成版；「恢复默认」回到自动生成。",
            );
            ui.add_space(6.0);
            ui.horizontal(|ui| {
                ui.spacing_mut().item_spacing.x = 4.0;
                desc(ui, "官方文档：");
                link_to(
                    ui,
                    "Proxmox Automated Installation（answer.toml 格式说明）↗",
                    ANSWER_DOC_URL,
                );
            });
            ui.add_space(6.0);
            warn_label(ui, "root 密码在下面是明文显示，注意不要让旁人看到或截图外发。");
            ui.add_space(10.0);
            // 编辑框固定高度（同 Go 版：弹窗固定 620，编辑框填满
            // 剩余高约 420），内容多长都不撑弹窗，框内滚动。
            // 有错误提示时编辑框相应缩短，弹窗总高不变；
            // 窗口太矮时按可用区封顶（下限 160）。
            let err_h = if self.custom_error.is_empty() { 0.0 } else { 25.0 };
            let editor_h = (CUSTOM_DIALOG_H - 207.0 - err_h)
                .min(screen_h - TITLEBAR_H - 24.0 - 207.0 - err_h)
                .max(160.0);
            // desired_rows 只定最小行数（填满固定高），
            // 内容行数超过时编辑框在 ScrollArea 内长高并滚动。
            let rows = (((editor_h - 20.0) / 16.0).floor() as usize).max(6);
            ScrollArea::vertical()
                .id_salt("answer_editor_scroll")
                .max_height(editor_h)
                .min_scrolled_height(editor_h)
                .auto_shrink([false, false])
                .show(ui, |ui| {
                    ui.add(
                        TextEdit::multiline(&mut self.answer_toml_text)
                            .frame(Frame::default()
                                .fill(Color32::from_rgb(0xF7, 0xF8, 0xFA))
                                .stroke(Stroke::new(1.0, INPUT_BORDER))
                                .corner_radius(CornerRadius::same(6))
                                .inner_margin(Margin::same(10)))
                            .code_editor()
                            .desired_width(ui.available_width() - 22.0)
                            .desired_rows(rows),
                    );
                });
            if !self.custom_error.is_empty() {
                ui.add_space(8.0);
                ui.label(
                    RichText::new(&self.custom_error)
                        .size(12.0)
                        .color(DANGER),
                );
            }
            ui.add_space(12.0);
            ui.horizontal(|ui| {
                if plain_button(ui, "恢复默认", [84.0, 36.0]) {
                    restore = true;
                }
                ui.with_layout(Layout::right_to_left(Align::Center), |ui| {
                    ui.spacing_mut().item_spacing.x = 10.0;
                    if orange_button(ui, "保存自定义配置", [130.0, 36.0], true) {
                        save = true;
                    }
                    if plain_button(ui, "取消", [62.0, 36.0]) {
                        cancel = true;
                    }
                });
            });
        });
        if x {
            close = true;
        }
        if restore {
            self.answer_toml_text = self.generated_answer.clone();
            self.custom_error.clear();
        }
        if cancel || close {
            self.show_custom_config = false;
        }
        if save {
            // 校验在 main.rs 接线前先做基础检查：空配置拦截，细校验由 core validate。
            let err = crate::core::validate_answer_toml(&self.answer_toml_text);
            if !err.is_empty() {
                self.custom_error = err;
            } else {
                self.saved_answer_toml = Some(self.answer_toml_text.clone());
                self.show_custom_config = false;
                self.log("已保存自定义配置（answer.toml）");
            }
        }
    }

    fn advanced_dialog(&mut self, ctx: &egui::Context) {
        if !self.show_advanced {
            return;
        }
        self.dim(ctx);
        let screen_h = ctx.content_rect().height();
        // 上限 880 同 Go 版，再与标题栏下方可用区取小（dialog 内处理）
        let x = Self::dialog(ctx, "advanced_dialog", "高级", DIALOG_W, true, 12.0, 880.0, |ui| {
            ScrollArea::vertical()
                .id_salt("advanced_scroll")
                // 可用区扣弹窗内边距 32、标题行 28、标题间距 12；
                // auto_shrink 纵向 true：内容放得下按内容高不滚动，
                // 放不下到上限才滚动（false 会恒占满上限留空白）。
                .max_height(
                    (screen_h - TITLEBAR_H - 24.0 - 32.0 - 28.0 - 12.0)
                        .min(880.0 - 32.0 - 28.0 - 12.0)
                        .max(200.0),
                )
                .auto_shrink([false, true])
                .show(ui, |ui| {
                    ui.set_width(ui.available_width() - 4.0);
                    // 卡片一：answer 获取方式
                    card(ui, "answer 获取方式", |ui| {
                        field(ui, "answer 获取方式（官方三种）", |ui, w| {
                            combo(
                                ui,
                                "answer_fetch",
                                &mut self.answer_fetch,
                                &AnswerFetch::ALL,
                                |m| m.label().to_string(),
                                w,
                            );
                        });
                        ui.add_space(10.0);
                        match self.answer_fetch {
                            AnswerFetch::EmbeddedIso => {
                                desc(ui, "answer.toml 直接注入 ISO，本机安装和导出 ISO 都用界面选项（或自定义配置）生成的那份。");
                            }
                            AnswerFetch::Http => {
                                field(ui, "answer URL（留空 = DHCP option 250 / DNS TXT 提供）", |ui, w| {
                                    text_input(ui, &mut self.answer_http_url, "http://192.168.1.10:8080/answer", w);
                                });
                                ui.add_space(10.0);
                                field(ui, "证书指纹（可选，仅 https，SHA256）", |ui, w| {
                                    text_input(ui, &mut self.cert_fp, "AA:BB:…（自签名证书时填）", w);
                                });
                                ui.add_space(10.0);
                                desc(ui, "重启/启动后安装器靠 DHCP 联网，向该 URL 发送 POST 请求获取 answer.toml（不跟随重定向，URL 须指向最终地址）。服务端可用 autopve：GUI 配置，answer 托管在 http://host:8080/answer。");
                                ui.add_space(10.0);
                                ui.horizontal(|ui| {
                                    ui.spacing_mut().item_spacing.x = 4.0;
                                    desc(ui, "服务端示例：");
                                    link_to(ui, "natankeddem/autopve ↗", AUTOPVE_URL);
                                });
                            }
                            AnswerFetch::Partition => {
                                field(ui, "分区卷标", |ui, w| {
                                    text_input(ui, &mut self.partition_label, "proxmox-ais", w);
                                });
                                ui.add_space(10.0);
                                desc(ui, "安装器从该卷标的分区根目录读 answer.toml（建议 FAT32 U 盘/小分区，卷标改成上面这个；自定义卷标需 PVE 8.3+）。");
                            }
                        }
                    });
                    // 卡片二：首次开机脚本
                    card(ui, "首次开机脚本", |ui| {
                        two_col(
                            ui,
                            |ui| {
                                field(ui, "方式（官方 [first-boot]，需 PVE 8.3+）", |ui, w| {
                                    combo(
                                        ui,
                                        "first_boot",
                                        &mut self.first_boot_script,
                                        &FirstBootScript::ALL,
                                        |m| m.label().to_string(),
                                        w,
                                    );
                                });
                            },
                            |ui| {
                                field(ui, "执行时机", |ui, w| {
                                    let opts: Vec<String> = ORDERING_OPTIONS
                                        .iter()
                                        .map(|s| s.to_string())
                                        .collect();
                                    index_combo(
                                        ui,
                                        "first_boot_ordering",
                                        &mut self.first_boot_ordering,
                                        &opts,
                                        w,
                                    );
                                });
                            },
                        );
                        ui.add_space(10.0);
                        match self.first_boot_script {
                            FirstBootScript::None => desc(ui, "不启用。"),
                            FirstBootScript::Embedded => {
                                ui.horizontal(|ui| {
                                    ui.label(
                                        RichText::new("脚本内容（最大 1 MiB）")
                                            .size(12.0)
                                            .color(TEXT_MUTED),
                                    );
                                    ui.with_layout(
                                        Layout::right_to_left(Align::Center),
                                        |ui| {
                                            ui.spacing_mut().item_spacing.x = 8.0;
                                            if plain_button(
                                                ui,
                                                "选择脚本/二进制文件…",
                                                [168.0, 26.0],
                                            ) {
                                                self.pending_action =
                                                    Some(Action::BrowseFirstBootFile);
                                            }
                                            if !self.first_boot_file_name.is_empty()
                                                && plain_button(ui, "清除文件", [76.0, 26.0])
                                            {
                                                self.first_boot_file.clear();
                                                self.first_boot_file_name.clear();
                                                self.first_boot_warn.clear();
                                                self.first_boot_file_info.clear();
                                            }
                                        },
                                    );
                                });
                                ui.add_space(4.0);
                                let binary = !self.first_boot_file.is_empty();
                                // 编辑框固定高 120（同 Go 版），脚本再长
                                // 也不撑高弹窗，框内滚动。
                                ui.add_enabled_ui(!binary, |ui| {
                                    ScrollArea::vertical()
                                        .id_salt("first_boot_editor_scroll")
                                        .max_height(SCRIPT_EDITOR_H)
                                        .min_scrolled_height(SCRIPT_EDITOR_H)
                                        .auto_shrink([false, false])
                                        .show(ui, |ui| {
                                            ui.add(
                                                TextEdit::multiline(
                                                    &mut self.first_boot_script_text,
                                                )
                                                .frame(Frame::default()
                                                    .fill(Color32::from_rgb(0xF7, 0xF8, 0xFA))
                                                    .stroke(Stroke::new(1.0, INPUT_BORDER))
                                                    .corner_radius(CornerRadius::same(6))
                                                    .inner_margin(Margin::same(10)))
                                                .code_editor()
                                                .desired_width(ui.available_width() - 22.0)
                                                .desired_rows(6),
                                            );
                                        });
                                });
                                if !self.first_boot_file_info.is_empty() {
                                    ui.add_space(10.0);
                                    desc(ui, &self.first_boot_file_info.clone());
                                }
                                ui.add_space(10.0);
                                desc(ui, "装完首次开机自动执行一次。支持粘贴、选 .sh 或二进制文件（≤1 MiB，二进制须与 ISO 同架构）。");
                            }
                            FirstBootScript::Http => {
                                field(ui, "脚本 URL", |ui, w| {
                                    text_input(
                                        ui,
                                        &mut self.first_boot_script_url,
                                        "http://…/first-boot.sh",
                                        w,
                                    );
                                });
                                ui.add_space(10.0);
                                desc(ui, "装完首次开机从该 URL 下载脚本/二进制执行一次（≤1 MiB，二进制须与 ISO 同架构）。");
                            }
                        }
                    });
                    // 卡片三：导出（最后一张不留尾距）
                    card_trail(ui, "导出", 0.0, |ui| {
                        desc(ui, "导出自动安装 ISO：按上面的获取方式生成 ISO 保存到自选位置，不改引导、不重启。刻 U 盘启动后 10 秒自动进入无人值守安装。ISO 来源同主界面（本地/在线下载）。");
                        ui.add_space(10.0);
                        ui.horizontal(|ui| {
                            ui.spacing_mut().item_spacing.x = 10.0;
                            if orange_button(ui, "导出自动安装 ISO…", [168.0, 36.0], !self.busy) {
                                self.pending_action = Some(Action::ExportIso);
                            }
                            if plain_button(ui, "导出 answer.toml…", [156.0, 36.0]) {
                                self.pending_action = Some(Action::ExportAnswer);
                            }
                        });
                        ui.add_space(10.0);
                        desc(ui, "导出 answer.toml 方便放到独立分区，或上传到 autopve 等服务端。文件含 root 密码明文，注意保管。");
                    });
                });
        });
        if x {
            self.show_advanced = false;
        }
    }

    fn confirm_dialog(&mut self, ctx: &egui::Context) {
        let Some(kind) = self.confirm else { return };
        self.dim(ctx);
        let (title, body, ok_text) = match kind {
            ConfirmKind::StartInstall => (
                "确认开始制作？",
                format!(
                    "目标硬盘：{}\n重启后将自动安装 Proxmox VE，该硬盘数据将被全部清空且不可恢复。\n请确认已备份重要数据。",
                    self.target_disk_label()
                ),
                "确认开始",
            ),
            ConfirmKind::RebootNow => (
                "确认立即重启？",
                "将立即重启电脑并进入自动安装流程，目标硬盘将被清空。\n请确认已保存所有工作并备份数据。"
                    .to_string(),
                "确认重启",
            ),
        };
        let mut ok = false;
        let mut cancel = false;
        let x = Self::dialog(ctx, "confirm_dialog", title, 520.0, false, 12.0, f32::MAX, |ui| {
            ui.label(RichText::new(body).size(13.0).color(TEXT_MAIN));
            ui.add_space(14.0);
            ui.horizontal(|ui| {
                ui.with_layout(Layout::right_to_left(Align::Center), |ui| {
                    ui.spacing_mut().item_spacing.x = 10.0;
                    if orange_button(ui, ok_text, [92.0, 36.0], true) {
                        ok = true;
                    }
                    if plain_button(ui, "取消", [62.0, 36.0]) {
                        cancel = true;
                    }
                });
            });
        });
        if x || cancel {
            self.confirm = None;
        }
        if ok {
            self.pending_action = Some(match kind {
                ConfirmKind::StartInstall => Action::StartInstall,
                ConfirmKind::RebootNow => Action::RebootNow,
            });
            self.confirm = None;
        }
    }
}

impl App {
    /// 主页（标题栏 + 内容 + 底部栏），抽出来供无头测试量高度。
    fn main_page(&mut self, ui: &mut egui::Ui) {
        let ctx = ui.ctx().clone();
        egui::CentralPanel::default()
            .frame(Frame::default().fill(PAGE_BG).inner_margin(Margin::ZERO))
            .show(ui, |ui| {
                ui.spacing_mut().item_spacing = egui::vec2(10.0, 0.0);
                self.title_bar(ui);
                // 主内容：弹窗时由遮罩拦截层挡点击（真模态，不额外淡化），
                // 标题栏三按钮单独层仍可点
                ui.scope(|ui| {
                    let content_h = (ui.available_height() - 36.0).max(160.0);
                    let out = ScrollArea::vertical()
                        .id_salt("main_scroll")
                        .max_height(content_h)
                        .auto_shrink([false, false])
                        .show(ui, |ui| {
                            Frame::default()
                                .inner_margin(Margin {
                                    left: 16,
                                    right: 16,
                                    top: 10,
                                    bottom: 4,
                                })
                                .show(ui, |ui| {
                                    ui.set_width(ui.available_width());
                                    self.basic_card(ui);
                                    self.network_card(ui);
                                    self.hardware_card(ui);
                                    self.iso_card(ui);
                                    self.action_row(ui);
                                    self.log_card(ui);
                                })
                                .response
                                .rect
                                .height()
                        });
                    // 内容刚好填满窗口：实测内容高与视口差多少，
                    // 日志框就补/缩多少（下限 80、上限 400）。
                    // 默认状态一帧后即不多不少、不滚动、无空白；
                    // 展开静态 IP 等额外行时先缩日志，缩到下限才整页滚动；
                    // 最大化时日志长高填满。字体度量差异也自动吸收。
                    let measured = out.inner;
                    self.last_main_content_h = measured;
                    self.last_main_viewport_h = content_h;
                    let diff = content_h - measured;
                    if diff.abs() > 0.5 {
                        let new_h = (self.log_h + diff).clamp(80.0, 400.0);
                        if (new_h - self.log_h).abs() > 0.5 {
                            self.log_h = new_h;
                            ctx.request_repaint();
                        }
                    }
                    Frame::default()
                        .fill(Color32::WHITE)
                        .inner_margin(Margin {
                            left: 16,
                            right: 16,
                            top: 0,
                            bottom: 0,
                        })
                        .show(ui, |ui| {
                            ui.set_width(ui.available_width());
                            self.bottom_bar(ui);
                        });
                });
            });
    }
}

impl eframe::App for App {
    fn ui(&mut self, ui: &mut egui::Ui, _frame: &mut eframe::Frame) {
        let ctx = ui.ctx().clone();
        // 最大化状态以系统为准同步（Win+↑、拖到顶贴边等不经按钮的
        // 最大化也要对：还原图标、缩放区开关都靠它）
        if let Some(maximized) = ctx.input(|i| i.viewport().maximized) {
            self.maximized = maximized;
        }
        let modal = self.modal_open();
        if modal && !self.was_modal {
            ctx.memory_mut(|m| { if let Some(id) = m.focused() { m.surrender_focus(id); } });
        }
        self.was_modal = modal;
        self.main_page(ui);
        self.custom_config_dialog(&ctx);
        self.advanced_dialog(&ctx);
        self.confirm_dialog(&ctx);
        self.title_buttons(&ctx);
        self.resize_edges(&ctx);
    }
}

#[cfg(test)]
mod dialog_size_tests {
    use super::*;

    fn run_frames(ctx: &egui::Context, app: &mut App, frames: usize) {
        for i in 0..frames {
            let mut input = egui::RawInput::default();
            input.screen_rect = Some(egui::Rect::from_min_size(
                egui::Pos2::ZERO,
                egui::vec2(760.0, 948.0),
            ));
            input.time = Some(i as f64 * 0.016);
            let out = ctx.run_ui(input, |ui| {
                let ctx = ui.ctx().clone();
                app.custom_config_dialog(&ctx);
                app.advanced_dialog(&ctx);
                app.confirm_dialog(&ctx);
            });
            out.drop_without_applying_deltas();
        }
    }

    fn rect(ctx: &egui::Context, id: &str) -> egui::Rect {
        ctx.memory(|m| m.area_rect(egui::Id::unique(id)))
            .expect("dialog area rect")
    }

    #[test]
    fn advanced_dialog_expands_to_content_and_shrinks() {
        let ctx = egui::Context::default();
        let mut app = App::default();
        app.show_advanced = true;
        app.first_boot_script = FirstBootScript::Embedded;
        run_frames(&ctx, &mut app, 4);
        let r = rect(&ctx, "advanced_dialog");
        // 内容约 660 + 弹窗 chrome，远超旧的约 370；上限为可用区 864
        eprintln!("advanced embedded height={} top={} center_y={}", r.height(), r.min.y, r.center().y);
        assert!(r.height() > 600.0, "advanced height {}", r.height());
        assert!(r.height() <= 864.0, "advanced height {}", r.height());
        assert!(r.min.y >= 71.0, "advanced top {}", r.min.y);
        assert!((r.center().y - 504.0).abs() < 2.0, "center {}", r.center().y);
        let tall = r.height();

        // 切到内容少的组合应收紧
        app.first_boot_script = FirstBootScript::None;
        run_frames(&ctx, &mut app, 4);
        let r = rect(&ctx, "advanced_dialog");
        eprintln!("advanced none height={}", r.height());
        assert!(r.height() < tall - 100.0, "shrunk height {}", r.height());

        // 再切回内容多的组合应重新长高（不被上一帧尺寸卡住）
        app.first_boot_script = FirstBootScript::Embedded;
        app.answer_fetch = AnswerFetch::Http;
        run_frames(&ctx, &mut app, 4);
        let r = rect(&ctx, "advanced_dialog");
        eprintln!("advanced http+embedded height={} top={}", r.height(), r.min.y);
        assert!(r.height() > tall, "regrown height {} vs {tall}", r.height());
        assert!(r.height() <= 864.0, "advanced height {}", r.height());
        assert!(r.min.y >= 71.0, "advanced top {}", r.min.y);
    }

    #[test]
    fn custom_dialog_editor_fixed_height() {
        let ctx = egui::Context::default();
        let mut app = App::default();
        app.show_custom_config = true;
        app.answer_toml_text = (0..17)
            .map(|i| format!("key{i} = \"v\""))
            .collect::<Vec<_>>()
            .join("\n");
        run_frames(&ctx, &mut app, 4);
        let r = rect(&ctx, "custom_dialog");
        eprintln!("custom 17 lines height={} top={}", r.height(), r.min.y);
        // 固定高约 620（同 Go 版），不随内容收紧/撑长
        assert!((r.height() - CUSTOM_DIALOG_H).abs() < 12.0, "custom height {}", r.height());
        assert!(r.min.y >= 71.0, "custom top {}", r.min.y);
        let short = r.height();

        // 内容变长：编辑框固定高、框内滚动，弹窗高度不变
        app.answer_toml_text = (0..60)
            .map(|i| format!("key{i} = \"v\""))
            .collect::<Vec<_>>()
            .join("\n");
        run_frames(&ctx, &mut app, 4);
        let r = rect(&ctx, "custom_dialog");
        eprintln!("custom 60 lines height={} top={}", r.height(), r.min.y);
        assert!((r.height() - short).abs() < 2.0, "fixed height {} vs {short}", r.height());

        // 内容变少：同样不变矮
        app.answer_toml_text = "key = \"v\"".into();
        run_frames(&ctx, &mut app, 4);
        let r = rect(&ctx, "custom_dialog");
        eprintln!("custom 1 line height={}", r.height());
        assert!((r.height() - short).abs() < 2.0, "fixed height {} vs {short}", r.height());
    }

    #[test]
    fn advanced_script_editor_fixed_height() {
        let ctx = egui::Context::default();
        let mut app = App::default();
        app.show_advanced = true;
        app.first_boot_script = FirstBootScript::Embedded;
        app.first_boot_script_text = "#!/bin/sh\necho hi\n".into();
        run_frames(&ctx, &mut app, 4);
        let short = rect(&ctx, "advanced_dialog").height();
        eprintln!("advanced short script height={short}");

        // 脚本变长：编辑框固定 120 框内滚动，弹窗不撑高
        app.first_boot_script_text = (0..60)
            .map(|i| format!("echo line{i}"))
            .collect::<Vec<_>>()
            .join("\n");
        run_frames(&ctx, &mut app, 4);
        let long = rect(&ctx, "advanced_dialog").height();
        eprintln!("advanced long script height={long}");
        assert!((long - short).abs() < 2.0, "fixed height {long} vs {short}");
    }

    #[test]
    fn main_page_fills_default_window() {
        let ctx = egui::Context::default();
        install_cjk_font(&ctx);
        apply_styles(&ctx);
        let mut app = App::default();
        for i in 0..6 {
            let mut input = egui::RawInput::default();
            input.screen_rect = Some(egui::Rect::from_min_size(
                egui::Pos2::ZERO,
                egui::vec2(760.0, 948.0),
            ));
            input.time = Some(i as f64 * 0.016);
            let out = ctx.run_ui(input, |ui| app.main_page(ui));
            out.drop_without_applying_deltas();
        }
        eprintln!(
            "main content={} viewport={} log_h={}",
            app.last_main_content_h, app.last_main_viewport_h, app.log_h
        );
        // 视口 = 948 - 标题栏 60 - 底部栏 36 = 852，内容刚好填满
        assert!((app.last_main_viewport_h - 852.0).abs() < 1.0);
        assert!(
            (app.last_main_content_h - app.last_main_viewport_h).abs() <= 1.5,
            "content {} vs viewport {}",
            app.last_main_content_h,
            app.last_main_viewport_h
        );
    }

    #[test]
    fn resize_zones_cover_edges_and_corners() {
        let rect = egui::Rect::from_min_size(egui::Pos2::ZERO, egui::vec2(760.0, 948.0));
        let zones = resize_zones(rect);
        assert_eq!(zones.len(), 8);
        // 四边中点、四角都在对应区内，方向/光标对位
        let cases = [
            (egui::pos2(380.0, 3.0), ResizeDirection::North, CursorIcon::ResizeNorth),
            (egui::pos2(380.0, 945.0), ResizeDirection::South, CursorIcon::ResizeSouth),
            (egui::pos2(3.0, 474.0), ResizeDirection::West, CursorIcon::ResizeWest),
            (egui::pos2(757.0, 474.0), ResizeDirection::East, CursorIcon::ResizeEast),
            (egui::pos2(3.0, 3.0), ResizeDirection::NorthWest, CursorIcon::ResizeNorthWest),
            (egui::pos2(757.0, 3.0), ResizeDirection::NorthEast, CursorIcon::ResizeNorthEast),
            (egui::pos2(3.0, 945.0), ResizeDirection::SouthWest, CursorIcon::ResizeSouthWest),
            (egui::pos2(757.0, 945.0), ResizeDirection::SouthEast, CursorIcon::ResizeSouthEast),
        ];
        for (pos, dir, cursor) in cases {
            let hit = zones.iter().find(|(r, _, _)| r.contains(pos));
            assert!(hit.is_some(), "no resize zone at {pos:?}");
            let (_, d, c) = hit.unwrap();
            assert_eq!(*d, dir, "dir at {pos:?}");
            assert_eq!(*c, cursor, "cursor at {pos:?}");
        }
        // 区与区不重叠（贴边相邻不算），窗口内部不被缩放区盖住
        for i in 0..zones.len() {
            for j in i + 1..zones.len() {
                let inter = zones[i].0.intersect(zones[j].0);
                assert!(
                    inter.width() <= 0.0 || inter.height() <= 0.0,
                    "zones {i} {j} overlap {inter:?}"
                );
            }
        }
        assert!(zones.iter().all(|(r, _, _)| !r.contains(egui::pos2(380.0, 474.0))));
    }

    #[test]
    fn button_hover_darkens_like_go() {
        // Go 版 hover = bg * 0.92：白底变灰、橙底变深橙
        assert_eq!(darken(Color32::WHITE, 0.92), Color32::from_rgb(234, 234, 234));
        let orange_hover = darken(ORANGE, 0.92);
        assert!(orange_hover.r() < ORANGE.r());
        assert!(orange_hover.g() < ORANGE.g());
        assert_eq!(orange_hover.b(), 0);
    }
}
