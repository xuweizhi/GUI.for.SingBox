// Shared with the latency selector. Keep these phrases independent of the UI language.
export const subscriptionNotice =
  /剩余流量|下次重置|重置剩余|套餐到期|套餐过期时间|线路持续更新|企业套餐/i
export const regionNotice = new RegExp(
  subscriptionNotice.source +
    '|剩餘流量|下次重設|套餐過期|流量重置|到期时间|到期時間|traffic remaining|remaining traffic|expires? (on|at)|next reset',
  'i',
)

// Only match codes as whole alphabetic tokens. HK01 is valid, US in Australia is not.
const region = (code: string, flag: string, local: string, english: string) => ({
  code,
  flag,
  include: [flag, local, '(^|[^a-z])(' + code + '|' + english + ')($|[^a-z])'].join('|'),
})
export const regionPresets = [
  region('HK', '🇭🇰', '香港', 'hong[ -]?kong'),
  region('TW', '🇹🇼', '台湾|台灣|臺灣', 'taiwan'),
  region('JP', '🇯🇵', '日本|东京|東京|大阪', 'japan'),
  region('SG', '🇸🇬', '新加坡|狮城|獅城', 'singapore'),
  region('KR', '🇰🇷', '韩国|韓國|首尔|首爾', '(south[ -]?)?korea'),
  region('US', '🇺🇸', '美国|美國', 'usa|united states( of america)?'),
  region('GB', '🇬🇧', '英国|英國', 'uk|united kingdom|britain'),
  region('DE', '🇩🇪', '德国|德國', 'germany'),
  region('FR', '🇫🇷', '法国|法國', 'france'),
  region('CA', '🇨🇦', '加拿大', 'canada'),
  region('AU', '🇦🇺', '澳大利亚|澳大利亞|澳洲', 'australia'),
  region('RU', '🇷🇺', '俄罗斯|俄羅斯', 'russia'),
  region('BR', '🇧🇷', '巴西', 'brazil'),
  region('IN', '🇮🇳', '印度(?!尼西[亚亞])', 'india'),
  region('ID', '🇮🇩', '印度尼西[亚亞]|印尼', 'indonesia'),
  region('VN', '🇻🇳', '越南', 'vietnam'),
  region('MX', '🇲🇽', '墨西哥', 'mexico'),
]
